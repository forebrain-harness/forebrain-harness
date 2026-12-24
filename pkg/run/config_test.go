package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/opencode"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// AgentModel is the one answer to "which model does this agent run on", the
// way the runtime routes its calls: a dispatch-time override wins, then the
// type's own chain, then the conversation's model — with the reasoning effort
// that same configuration gives the model it names.
func TestAgentModelResolvesEachKindOfAgent(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid",
		Params: appcfg.LLMRequestParams(`{"reasoning":{"effort":"xhigh"}}`),
	}, appcfg.AgentLLMProviderConfig{
		Provider: "zhipuai", Model: "glm-5.3-flash", APIKey: "key", BaseURL: "https://example.invalid",
		Params: appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`),
	}, appcfg.AgentLLMProviderConfig{
		Provider: "deepseek", Model: "deepseek-v4-flash", APIKey: "key", BaseURL: "https://example.invalid",
		Params: appcfg.LLMRequestParams(`{"reasoning":{"effort":"medium"}}`),
	}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-3"}},
		Definitions: map[string]appcfg.AgentDefinition{
			"main":            {DefaultModel: "llm-1"},
			"explore":         {},
			"general-purpose": {},
		},
	}}
	r := &Runner{Deps: (&Deps{}).WithConfig(cfg)}

	provider, model, effort := AgentModel(r, "session-1", nil)
	if provider != "zhipuai" || model != "glm-5.3" || effort != "xhigh" {
		t.Fatalf("primary = %s/%s %s, want the conversation's model and its effort", provider, model, effort)
	}

	// A fork and a typed subagent without a chain of their own run on the
	// conversation's model, exactly as the runtime routes them.
	for _, entry := range []*agent.HistoryEntry{
		{AgentKind: "fork"},
		{AgentKind: "typed", AgentType: "general-purpose"},
	} {
		provider, model, effort = AgentModel(r, "session-1", entry)
		if provider != "zhipuai" || model != "glm-5.3" || effort != "xhigh" {
			t.Fatalf("%s = %s/%s %s, want the conversation's model", entry.AgentKind, provider, model, effort)
		}
	}

	// A typed subagent with a global row of its own
	// (agents.subagent_models.explore) runs on it, with the effort that row
	// configures.
	provider, model, effort = AgentModel(r, "session-1", &agent.HistoryEntry{AgentKind: "typed", AgentType: "explore"})
	if provider != "deepseek" || model != "deepseek-v4-flash" || effort != "medium" {
		t.Fatalf("typed with its own chain = %s/%s %s", provider, model, effort)
	}

	// A dispatch-time override outranks both, and its effort comes from the
	// provider entry that model resolves to — the same entry
	// ConfiguredModelClient builds the client from.
	provider, model, effort = AgentModel(r, "session-1", &agent.HistoryEntry{
		AgentKind: "typed", AgentType: "plan-reviewer",
		ModelProvider: "zhipuai", Model: "glm-5.3-flash",
	})
	if provider != "zhipuai" || model != "glm-5.3-flash" || effort != "high" {
		t.Fatalf("override = %s/%s %s, want the picked model and its own effort", provider, model, effort)
	}
}

// The effort AgentModel answers has to belong to the model it names. A
// terminal that entered an existing session never activated that session's
// model, and the gateway never does either, so the runner's published
// snapshot stays on whichever entry the runtime was built with — a different
// model's effort. The field showed a glm-5.3 conversation (configured xhigh)
// running at the snapshot's "high", and that wrong pin is what its requests
// were sent with.
func TestAgentModelAnswersTheEffortOfTheModelItNames(t *testing.T) {
	store := newPromptStateStore(t)
	ctx := context.Background()
	const sid = "session-glm"

	cfg := newPrimaryModelRoot(
		primaryModelEntry("opencode-go", "step-5-preview", "key", "https://example.invalid",
			appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`)),
		primaryModelEntry("zhipuai", "glm-5.3", "key", "https://example.invalid",
			appcfg.LLMRequestParams(`{"reasoning":{"effort":"xhigh"}}`)),
	)
	r := loadPrimaryModelRunner(t, cfg)
	r.SessionStore = store
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	// The snapshot is the configuration's first entry, a different model than
	// the session runs: this is the state that used to answer for both.
	requireSelection(t, r, "opencode-go", "step-5-preview", "high")
	pinEffort := func(effort string) {
		t.Helper()
		if _, err := store.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
			Provider: "zhipuai", Model: "glm-5.3", Effort: effort,
		}); err != nil {
			t.Fatalf("SaveSessionModelSelection(%q): %v", effort, err)
		}
	}
	agents := []struct {
		name  string
		entry *agent.HistoryEntry
	}{
		{"primary", nil},
		{"typed without a chain", &agent.HistoryEntry{AgentKind: "typed", AgentType: "general-purpose"}},
	}

	pinEffort("xhigh")
	for _, a := range agents {
		provider, model, effort := AgentModel(r, sid, a.entry)
		if provider != "zhipuai" || model != "glm-5.3" || effort != "xhigh" {
			t.Fatalf("%s = %s/%s %s, want the session's model with its own effort", a.name, provider, model, effort)
		}
	}

	// An empty effort on the row is an explicit "the model's default" pin, not
	// "read the other model's effort": the chain entry's own value is what the
	// run then falls back to, and the pin says nothing.
	pinEffort("")
	for _, a := range agents {
		provider, model, effort := AgentModel(r, sid, a.entry)
		if provider != "zhipuai" || model != "glm-5.3" || effort != "" {
			t.Fatalf("%s with an empty pin = %s/%s %q, want the session's model and no effort", a.name, provider, model, effort)
		}
	}
}

// TestNewLLMForAgentTypeNilConfig verifies graceful degradation: a nil config
// yields no client and no error, so callers can treat the feature as disabled.
func TestNewLLMForAgentTypeNilConfig(t *testing.T) {
	c, err := NewLLMForAgentType(nil, "goal-evaluator")
	if err != nil {
		t.Fatalf("nil config should not error, got %v", err)
	}
	if c != nil {
		t.Fatalf("nil config should yield nil client, got %v", c)
	}
}

// TestResolvedAgentProvidersIsInstallWide pins the owner's 2026-11-07 ruling
// (plan 260): one install-wide model list, so the agent type no longer narrows
// it — main's models and a dedicated definition's are both in the chain, in
// view order (main's list, then the other definitions by name).
func TestResolvedAgentProvidersIsInstallWide(t *testing.T) {
	mainProv := appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"}
	dedProv := appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o-mini"}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(mainProv, dedProv),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main":           {DefaultModel: "llm-1"},
				"goal-evaluator": {DefaultModel: "llm-2"},
			},
		},
	}
	for _, agentType := range []string{"main", "goal-evaluator", "goal-evaluator-unconfigured"} {
		got := resolvedAgentProviders(cfg, agentType)
		if len(got) != 2 || got[0].Model != mainProv.Model || got[1].Model != dedProv.Model {
			t.Fatalf("agent %q: expected the install-wide chain [%s %s], got %+v",
				agentType, mainProv.Model, dedProv.Model, got)
		}
	}
}

func TestOpenAIPromptCachingOnlyTargetsOpenAI(t *testing.T) {
	tests := map[string]bool{
		"anthropic":  false,
		"deepseek":   false,
		"zhipuai":    false,
		"moonshotai": false,
		"openai":     true,
		"alibaba":    false,
	}
	for provider, want := range tests {
		if got := openAIPromptCaching(provider); got != want {
			t.Errorf("openAIPromptCaching(%q) = %t, want %t", provider, got, want)
		}
	}
}

func TestNewLLMFromYAMLRequiresExplicitMainFields(t *testing.T) {
	for _, k := range []string{
		"OPENAI_API_KEY",
		"OPENAI_BASE_URL",
		"OPENROUTER_API_KEY",
		"ANTHROPIC_API_KEY",
		"DEEPSEEK_API_KEY",
		"DEEPSEEK_BASE_URL",
		"GOOGLE_API_KEY",
	} {
		t.Setenv(k, "")
	}
	for _, tc := range []struct {
		name string
		cfg  *LLMProviderYAML
		want string
	}{
		{
			name: "missing provider",
			cfg: &LLMProviderYAML{
				Model:  "gpt-5",
				APIKey: "k", BaseURL: "https://api.example/v1",
			},
			want: "llm provider is required",
		},
		{
			name: "missing model",
			cfg: &LLMProviderYAML{
				Provider: "openai",
				APIKey:   "k", BaseURL: "https://api.example/v1",
			},
			want: "llm model is required",
		},
		{
			name: "missing api key",
			cfg: &LLMProviderYAML{
				Provider: "openai",
				Model:    "gpt-5",
				BaseURL:  "https://api.example/v1",
			},
			want: "llm api_key is required",
		},
		{
			name: "missing base url",
			cfg: &LLMProviderYAML{
				Provider: "openai",
				Model:    "gpt-5",
				APIKey:   "k",
			},
			want: "llm base_url is required",
		},
		{
			name: "zhipuai accepted as openai-compatible provider",
			cfg: &LLMProviderYAML{
				Provider: "zhipuai",
				Model:    "glm-5.1",
				APIKey:   "k",
				BaseURL:  "https://api.z.ai/api/paas/v4",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewLLMFromYAML(tc.cfg)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("NewLLMFromYAML error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewLLMFromYAML error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestRunnerLoadDoesNotRegisterEnableThinkingTool(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "qwen-test",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
		Params:   appcfg.LLMRequestParams(`{"enable_thinking":true}`),
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	r := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg)}

	if err := r.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := string(r.MainYAMLConfig().LLMChain[0].Params); got != `{"enable_thinking":true}` {
		t.Fatalf("provider params = %q", got)
	}
	if strings.Contains(r.MainAgentDescription(), "enable_thinking") {
		t.Fatalf("agent prompt still mentions enable_thinking: %q", r.MainAgentDescription())
	}
	for _, tool := range r.LoadedTools() {
		if tool != nil && tool.Name() == "enable_thinking" {
			t.Fatalf("enable_thinking tool should not be registered")
		}
	}
}

func TestRunnerLoadDiscoversSkillsWithoutRegisteringThemAsTools(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatalf("create project marker: %v", err)
	}
	trustedProject, err := safety.Resolve(project)
	if err != nil {
		t.Fatalf("resolve project: %v", err)
	}
	if err := safety.MarkTrusted(home, trustedProject); err != nil {
		t.Fatalf("mark trusted project: %v", err)
	}
	// The launch project is declared, not inherited from the process: the
	// runner reads its project skills from here and never from the working
	// directory. No chdir, deliberately — a runtime that needs one is the bug
	// this froze away.
	launch, err := safety.ResolveProjectContext(home, project)
	if err != nil {
		t.Fatalf("resolve launch project: %v", err)
	}
	if err := skill.Install(home); err != nil {
		t.Fatalf("install system skills: %v", err)
	}
	writeRunnerSkillFile(t, filepath.Join(project, ".forebrain", "skills", "project-review", "SKILL.md"), `name: project-review
description: Project review mode`, "Project body")
	writeRunnerSkillFile(t, filepath.Join(home, "workspace", "skills", "caveman-commit", "SKILL.md"), `name: caveman-commit
description: Commit message mode`, "Hot body")
	writeRunnerSkillFile(t, filepath.Join(home, "skills", "shared-deck", "SKILL.md"), `name: shared-deck
description: Deck helper`, "Cold body")
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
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
	}
	r := &Runner{Deps: (&Deps{Home: home, LaunchProject: launch, ProjectRoot: project}).WithConfig(cfg)}

	if err := r.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	// No individual skill is a tool. They are described in the prompt catalog
	// and loaded through the one fixed skill tool, which is what keeps the tool
	// array — rendered ahead of the whole cached prefix — the same shape no
	// matter which skills are installed or which of them a turn uses.
	loaded := map[string]bool{}
	for _, tl := range r.LoadedTools() {
		if tl != nil {
			loaded[tl.Name()] = true
		}
	}
	for _, name := range []string{"project-review", "caveman-commit", "shared-deck"} {
		if loaded[name] {
			t.Fatalf("skill %q appeared in the tool table; skills belong to the prompt catalog", name)
		}
	}
	loadedSkills := map[string]tool.LoadedSkill{}
	for _, item := range r.Tools().LoadedSkills() {
		loadedSkills[item.Name] = item
	}
	systemSkillRoot, err := filepath.EvalSymlinks(filepath.Join(home, "skills", ".system"))
	if err != nil {
		t.Fatalf("resolve system skill root: %v", err)
	}
	// The fourth skill source is the installed system catalog. Every skill it
	// contributed is checked rather than one of them: the embedded assets
	// change, so naming one here would test nothing the day it is dropped, and
	// picking one from a map would pick a different one on every run.
	var systemSkills []string
	for name, item := range loadedSkills {
		if strings.HasPrefix(strings.TrimSpace(item.RootDir), systemSkillRoot+string(filepath.Separator)) {
			systemSkills = append(systemSkills, name)
		}
	}
	if len(systemSkills) == 0 {
		t.Fatalf("no system skill loaded from %s: %+v", systemSkillRoot, loadedSkills)
	}
	sort.Strings(systemSkills)
	for _, name := range systemSkills {
		if loaded[name] {
			t.Fatalf("system skill %q appeared in the tool table; skills belong to the prompt catalog", name)
		}
	}
	// The only skill-category tool metadata is the loader and the publish gate:
	// both act on the skill set and neither is a skill.
	skillMetas := []string{}
	for _, meta := range r.Tools().ToolMetas() {
		if strings.EqualFold(strings.TrimSpace(meta.Category), "skill") {
			skillMetas = append(skillMetas, strings.TrimSpace(meta.Name))
		}
	}
	sort.Strings(skillMetas)
	// And the tool table is byte-identical to one built with no skills at all.
	//
	// That is the property the cached prefix depends on — installing, renaming
	// or toggling a skill may move the catalog section and nothing that renders
	// ahead of the system prompt — and it is asserted directly rather than by
	// searching descriptions for skill names. A name search cannot state this
	// property: it passes a tool that leaks a skill under another spelling, and
	// fails a tool whose wording happens to contain a skill's name, which is
	// what a system skill called "plan" did to enter_plan_mode.
	got, want := renderedToolTable(t, r), toolTableWithoutSkills(t)
	// A comparison of two empty tables would pass while asserting nothing.
	if len(got) == 0 {
		t.Fatal("no tool table was rendered, so the comparison below would be vacuous")
	}
	if got != want {
		t.Fatalf("installed skills changed the tool table, which the whole cached prefix sits behind:\n with skills: %s\n without:     %s", got, want)
	}
	if len(skillMetas) != 2 || skillMetas[0] != "skill" || skillMetas[1] != "skill_publish" {
		t.Fatalf("skill-category tool metadata = %v, want exactly the skill loader and the publish gate", skillMetas)
	}
	// Every discovered skill is in the runtime catalog, which is what grants
	// read access to its directory. There is no always/deferred split any more:
	// that existed only to decide which skills entered the tool array.
	for _, name := range append([]string{"project-review", "caveman-commit", "shared-deck"}, systemSkills...) {
		if strings.TrimSpace(loadedSkills[name].RootDir) == "" {
			t.Fatalf("discovered skill %s missing from runtime catalog: %+v", name, loadedSkills)
		}
	}
	projectSkillRoot, err := filepath.EvalSymlinks(filepath.Join(project, ".forebrain", "skills", "project-review"))
	if err != nil {
		t.Fatalf("resolve project skill root: %v", err)
	}
	if got, want := loadedSkills["project-review"].RootDir, projectSkillRoot; got != want {
		t.Fatalf("project skill root=%q want %q", got, want)
	}
	workspaceSkillRoot, err := filepath.EvalSymlinks(filepath.Join(home, "workspace", "skills", "caveman-commit"))
	if err != nil {
		t.Fatalf("resolve workspace skill root: %v", err)
	}
	if got, want := loadedSkills["caveman-commit"].RootDir, workspaceSkillRoot; got != want {
		t.Fatalf("workspace skill root=%q want %q", got, want)
	}
	sharedSkillRoot, err := filepath.EvalSymlinks(filepath.Join(home, "skills", "shared-deck"))
	if err != nil {
		t.Fatalf("resolve shared skill root: %v", err)
	}
	if got, want := loadedSkills["shared-deck"].RootDir, sharedSkillRoot; got != want {
		t.Fatalf("shared skill root=%q want %q", got, want)
	}
}

func TestNewLLMForAgentConfigUsesPrimaryProviderOnly(t *testing.T) {
	firstCalls := 0
	secondCalls := 0

	firstSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		firstCalls++
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusUnauthorized)
		_, _ = rw.Write([]byte(`{"error":{"message":"primary provider unauthorized"}}`))
	}))
	defer firstSrv.Close()

	secondSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		secondCalls++
		rw.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1,
			"model":   "gpt-5.5",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": "unexpected fallback success",
				},
				"finish_reason": "stop",
			}},
		}
		if err := json.NewEncoder(rw).Encode(resp); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
	defer secondSrv.Close()

	cfg := &AgentConfigYAML{
		LLMChain: []*LLMProviderYAML{
			{
				Provider: "openai",
				Model:    "primary",
				APIKey:   "test-key",
				BaseURL:  firstSrv.URL + "/v1",
			},
			{
				Provider: "openai",
				Model:    "secondary",
				APIKey:   "test-key",
				BaseURL:  secondSrv.URL + "/v1",
			},
		},
	}

	client, err := NewLLMForAgentConfig(cfg)
	if err != nil {
		t.Fatalf("NewLLMForAgentConfig error = %v", err)
	}
	if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err == nil || !strings.Contains(err.Error(), "primary provider unauthorized") {
		t.Fatalf("Execute error = %v, want primary provider error", err)
	}
	if firstCalls != 1 {
		t.Fatalf("primary calls = %d, want 1", firstCalls)
	}
	if secondCalls != 0 {
		t.Fatalf("secondary calls = %d, want 0", secondCalls)
	}
}

func writeRunnerSkillFile(t *testing.T, path, frontmatter, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	content := "---\n" + strings.TrimSpace(frontmatter) + "\n---\n" + strings.TrimSpace(body) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
}

// renderedToolTable is the tool array as the model receives it: every tool's
// name, description and schema, in order. It is what the prompt cache's prefix
// begins with, so two runtimes that render it identically are two runtimes a
// cached prefix survives between.
func renderedToolTable(t *testing.T, r *Runner) string {
	t.Helper()
	var sb strings.Builder
	for _, meta := range r.Tools().ToolMetas() {
		fmt.Fprintf(&sb, "\n%s\n%s\n%s\n", meta.Name, meta.Description, meta.InputSchema)
	}
	return sb.String()
}

// toolTableWithoutSkills builds the same runtime in a home where no skill is
// installed, so the caller can compare against a runtime where four are.
func toolTableWithoutSkills(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatalf("create bare project: %v", err)
	}
	trusted, err := safety.Resolve(project)
	if err != nil {
		t.Fatalf("resolve bare project: %v", err)
	}
	if err := safety.MarkTrusted(home, trusted); err != nil {
		t.Fatalf("trust bare project: %v", err)
	}
	bare := &Runner{Deps: (&Deps{Home: home}).WithConfig(&appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "qwen-test", APIKey: "test-key", BaseURL: "http://127.0.0.1:9/v1",
	}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		}},
	})}
	if err := bare.Load(); err != nil {
		t.Fatalf("load skill-free runtime: %v", err)
	}
	return renderedToolTable(t, bare)
}

// lspLateStub is the CodeIntelligence port with only the late-diagnostics
// half live: PeekLate answers from fields, AckLate records what the wrapper
// acknowledged. The rest of the port stays inert.
type lspLateStub struct {
	text  string
	token uint64
	peeks int
	acks  []struct {
		sid   string
		token uint64
	}
}

func (s *lspLateStub) Handles(absPath string) bool { return false }

func (s *lspLateStub) Query(ctx context.Context, q tool.CodeIntelQuery) (tool.CodeIntelResult, error) {
	return tool.CodeIntelResult{}, nil
}

func (s *lspLateStub) DidWrite(ctx context.Context, agentSessionID string, changes []tool.FileChange) tool.DiagnosticsDelta {
	return tool.DiagnosticsDelta{}
}

func (s *lspLateStub) DidRead(ctx context.Context, absPath string, content []byte) {}

func (s *lspLateStub) DidRunShell(ctx context.Context) {}

func (s *lspLateStub) PeekLate(agentSessionID string) (string, uint64) {
	s.peeks++
	return s.text, s.token
}

func (s *lspLateStub) AckLate(agentSessionID string, token uint64) {
	s.acks = append(s.acks, struct {
		sid   string
		token uint64
	}{agentSessionID, token})
}

// lspRecordingLLM captures what the wrapper handed the inner client, and can
// be scripted to fail so the caller's acknowledgement path is observable.
type lspRecordingLLM struct {
	err     error
	gotMsgs []llm.Message
	calls   int
}

func (m *lspRecordingLLM) Execute(_ context.Context, msgs []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.gotMsgs = append([]llm.Message(nil), msgs...)
	if m.err != nil {
		return nil, m.err
	}
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant}}, nil
}

func TestLSPReminderAppendedAndAcked(t *testing.T) {
	late := "Language server diagnostics changed for files you edited earlier in this session:"
	stub := &lspLateStub{text: late, token: 7}
	inner := &lspRecordingLLM{}
	w := wrapLSPDiagnosticsReminderLLM(inner, stub)
	sink := &reminderAdoptionSink{}
	ctx := withReminderAdoptionSink(llm.WithAgentSessionID(context.Background(), "sess-late"), sink)
	base := []llm.Message{llm.UserMessage(llm.Text("continue"))}
	if _, err := w.Execute(ctx, base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls=%d want 1", inner.calls)
	}
	if len(inner.gotMsgs) != 2 {
		t.Fatalf("messages=%d want 2 (request plus reminder)", len(inner.gotMsgs))
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	if last.Role != llm.RoleUser || !last.IsMeta {
		t.Fatalf("reminder must be an IsMeta user message, got %+v", last)
	}
	if got := llm.TextContent(last.Parts...); got != "<system-reminder>\n"+late+"\n</system-reminder>" {
		t.Fatalf("reminder body=%q", got)
	}
	// The incoming request is appended to, never mutated in place.
	if len(base) != 1 {
		t.Fatalf("caller's slice mutated: %d", len(base))
	}
	// The reminder is published to the orchestration loop at the request's end.
	adopted := sink.take()
	if len(adopted) != 1 || adopted[0].insertAt != 1 {
		t.Fatalf("reminder adoptions=%+v want one at the end of the request", adopted)
	}
	// Delivered once: the token is acknowledged only after the call succeeded.
	if len(stub.acks) != 1 || stub.acks[0].sid != "sess-late" || stub.acks[0].token != 7 {
		t.Fatalf("acks=%+v want AckLate(sess-late, 7)", stub.acks)
	}
}

func TestLSPReminderNotAckedOnError(t *testing.T) {
	stub := &lspLateStub{text: "late text", token: 3}
	inner := &lspRecordingLLM{err: errors.New("provider down")}
	w := wrapLSPDiagnosticsReminderLLM(inner, stub)
	ctx := llm.WithAgentSessionID(context.Background(), "sess-late-err")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("continue"))}, nil); err == nil {
		t.Fatal("inner error must propagate")
	}
	if stub.peeks != 1 {
		t.Fatalf("PeekLate calls=%d want 1", stub.peeks)
	}
	if len(stub.acks) != 0 {
		t.Fatalf("a failed call must not acknowledge, acks=%+v", stub.acks)
	}
}

func TestLSPReminderNoTextNoMessage(t *testing.T) {
	stub := &lspLateStub{token: 5}
	inner := &lspRecordingLLM{}
	w := wrapLSPDiagnosticsReminderLLM(inner, stub)
	ctx := llm.WithAgentSessionID(context.Background(), "sess-late-empty")
	base := []llm.Message{llm.UserMessage(llm.Text("continue"))}
	if _, err := w.Execute(ctx, base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(inner.gotMsgs) != 1 {
		t.Fatalf("messages=%d want the request unchanged", len(inner.gotMsgs))
	}
	if len(stub.acks) != 0 {
		t.Fatalf("nothing delivered, nothing acknowledged, acks=%+v", stub.acks)
	}
}

func TestLSPReminderNeedsSession(t *testing.T) {
	stub := &lspLateStub{text: "late text", token: 9}
	inner := &lspRecordingLLM{}
	w := wrapLSPDiagnosticsReminderLLM(inner, stub)
	base := []llm.Message{llm.UserMessage(llm.Text("continue"))}
	if _, err := w.Execute(context.Background(), base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if stub.peeks != 0 {
		t.Fatalf("PeekLate calls=%d want 0 without an agent session", stub.peeks)
	}
	if len(inner.gotMsgs) != 1 {
		t.Fatalf("messages=%d want the request unchanged", len(inner.gotMsgs))
	}
}

// TestAgentModelAndRoutingAgree pins that the context-based resolution a
// compaction reads and the record-based resolution surfaces draw answer the
// same question: for every kind of agent, building the context the way that
// agent really executes and asking agentModelFor must name the same provider
// and model AgentModel resolves from its history entry. The two drifting is
// how a compaction ends up sized by a model the run never talks to.
func TestAgentModelAndRoutingAgree(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v4-flash", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-2"}},
		Definitions: map[string]appcfg.AgentDefinition{
			"main":            {Primary: true, DefaultModel: "llm-1"},
			"explore":         {},
			"general-purpose": {},
		},
	}}
	r := &Runner{Deps: (&Deps{}).WithConfig(cfg)}

	cases := []struct {
		name string
		ctx  context.Context
		item *agent.HistoryEntry
	}{
		{
			name: "primary agent on the main thread",
			ctx:  WithQuerySource(context.Background(), "repl_main_thread"),
		},
		{
			name: "fork",
			ctx:  WithQuerySource(context.Background(), "agent:builtin:fork"),
			item: &agent.HistoryEntry{AgentKind: "fork"},
		},
		{
			name: "typed without a chain of its own",
			ctx:  tool.WithSubagentType(WithQuerySource(context.Background(), "agent:custom"), "general-purpose"),
			item: &agent.HistoryEntry{AgentKind: "typed", AgentType: "general-purpose"},
		},
		{
			name: "typed with its own chain",
			ctx:  tool.WithSubagentType(WithQuerySource(context.Background(), "agent:builtin:explore"), "explore"),
			item: &agent.HistoryEntry{AgentKind: "typed", AgentType: "explore"},
		},
		{
			name: "dispatch-time override",
			ctx: tool.WithSubagentType(
				WithSubagentModelOverride(
					WithQuerySource(context.Background(), "agent:custom"),
					SubagentModelOverride{Provider: "zhipuai", Model: "glm-5.3-flash"},
				), "plan-reviewer"),
			item: &agent.HistoryEntry{AgentKind: "typed", AgentType: "plan-reviewer", ModelProvider: "zhipuai", Model: "glm-5.3-flash"},
		},
	}
	for _, tc := range cases {
		ctxProvider, ctxModel := r.agentModelFor(tc.ctx)
		recProvider, recModel, _ := AgentModel(r, "session-1", tc.item)
		if ctxProvider != recProvider || ctxModel != recModel {
			t.Fatalf("%s: agentModelFor=%s/%s disagrees with AgentModel=%s/%s",
				tc.name, ctxProvider, ctxModel, recProvider, recModel)
		}
	}
}

// TestContextBudgetUsesEachAgentsOwnModel pins the per-agent half of the
// context gauge: the budget an agent's view shows must be sized by the window
// of the model that agent runs on — the same resolution AgentModel performs —
// never by the primary model's. A subagent on a smaller model would otherwise
// read "75%" of a window it does not have.
func TestContextBudgetUsesEachAgentsOwnModel(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v3.2", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "llm-2"}}, Definitions: map[string]appcfg.AgentDefinition{
		"main":            {Primary: true, DefaultModel: "llm-1"},
		"explore":         {},
		"general-purpose": {},
	}}}
	r := &Runner{Deps: (&Deps{}).WithConfig(cfg)}

	cases := []struct {
		name       string
		subagent   *agent.HistoryEntry
		usage      int
		wantAgent  string
		wantWindow int
		wantLeft   int
	}{
		{
			name:       "primary agent",
			usage:      450000,
			wantWindow: 1000000,
			wantLeft:   50,
		},
		{
			name:       "fork on the conversation's model",
			subagent:   &agent.HistoryEntry{TaskID: "task-fork", AgentKind: "fork"},
			usage:      450000,
			wantAgent:  "task-fork",
			wantWindow: 1000000,
			wantLeft:   50,
		},
		{
			name:       "typed subagent without a chain of its own",
			subagent:   &agent.HistoryEntry{TaskID: "task-general", AgentKind: "typed", AgentType: "general-purpose"},
			usage:      450000,
			wantAgent:  "task-general",
			wantWindow: 1000000,
			wantLeft:   50,
		},
		{
			name:       "typed subagent on its own smaller window",
			subagent:   &agent.HistoryEntry{TaskID: "task-explore", AgentKind: "typed", AgentType: "explore"},
			usage:      28800,
			wantAgent:  "task-explore",
			wantWindow: 128000,
			wantLeft:   75,
		},
		{
			name: "plan reviewer on the model the user picked",
			subagent: &agent.HistoryEntry{
				TaskID: "task-review", AgentKind: "typed", AgentType: PlanReviewSubagentType,
				ModelProvider: "zhipuai", Model: "glm-4.5",
			},
			usage:      29491,
			wantAgent:  "task-review",
			wantWindow: 131072,
			wantLeft:   75,
		},
	}
	for _, tc := range cases {
		got, ok := ContextBudget(r, "conversation-1", tc.subagent, tc.usage)
		if !ok {
			t.Fatalf("%s: ContextBudget returned false", tc.name)
		}
		if got.AgentID != tc.wantAgent {
			t.Errorf("%s: AgentID = %q, want %q", tc.name, got.AgentID, tc.wantAgent)
		}
		if got.ContextWindow != tc.wantWindow {
			t.Errorf("%s: ContextWindow = %d, want %d", tc.name, got.ContextWindow, tc.wantWindow)
		}
		if got.EffectiveWindow != tc.wantWindow {
			t.Errorf("%s: EffectiveWindow = %d, want %d", tc.name, got.EffectiveWindow, tc.wantWindow)
		}
		if got.PercentLeft != tc.wantLeft {
			t.Errorf("%s: PercentLeft = %d, want %d", tc.name, got.PercentLeft, tc.wantLeft)
		}
		if got.TokenUsage != tc.usage {
			t.Errorf("%s: TokenUsage = %d, want %d", tc.name, got.TokenUsage, tc.usage)
		}
	}

	// Usage 0 is a fresh context: the whole window, still per agent.
	fresh, ok := ContextBudget(r, "conversation-1", nil, 0)
	if !ok || fresh.TokenUsage != 0 || fresh.PercentLeft != 100 || fresh.ContextWindow != 1000000 {
		t.Fatalf("fresh primary context = %+v, want the whole 1M window at 100%%", fresh)
	}
	smallFresh, ok := ContextBudget(r, "conversation-1", &agent.HistoryEntry{TaskID: "task-explore", AgentKind: "typed", AgentType: "explore"}, 0)
	if !ok || smallFresh.TokenUsage != 0 || smallFresh.PercentLeft != 100 || smallFresh.ContextWindow != 128000 {
		t.Fatalf("fresh explore context = %+v, want the whole 128k window at 100%%", smallFresh)
	}

	// The configured auto-compact limit is part of the budget, for the
	// The configured auto-compaction percent is part of the budget, for the
	// subagent's window as much as the primary's.
	limited := &appcfg.Root{LLMModels: cfg.LLMModels, Agents: cfg.Agents, Compact: appcfg.CompactSection{AutoCompactPercent: 50}}
	rl := &Runner{Deps: (&Deps{}).WithConfig(limited)}
	// Half of the primary's 1M window, and half of the explore agent's 128k.
	primary, ok := ContextBudget(rl, "conversation-1", nil, 500000)
	if !ok || primary.AutoCompactThreshold != 500000 || primary.PercentLeft != 0 {
		t.Fatalf("primary budget at the configured threshold = %+v, want threshold 500000 and 0%% left", primary)
	}
	explore, ok := ContextBudget(rl, "conversation-1", &agent.HistoryEntry{TaskID: "task-explore", AgentKind: "typed", AgentType: "explore"}, 28800)
	if !ok || explore.AutoCompactThreshold != 64000 || explore.PercentLeft != 55 {
		t.Fatalf("explore budget under the configured threshold = %+v, want threshold 64000 and 55%% left", explore)
	}
}

// A conversation's model is one answer, and it is the conversation's own: the
// row a surface wrote, resolved against the live config the way turn entry
// resolves it. The rule a row-less session follows answers next — a session
// that never ran adopts the most recently used model, an older session with no
// row runs on the live configured default — and the runner's published
// snapshot answers last, for a row the config no longer offers and for an id
// that reaches no session at all.
func TestPrimaryModelStateForSessionPrefersTheConversationsRow(t *testing.T) {
	runner, store := newSessionRoutingRunner(t, nil)
	ctx := context.Background()
	for _, sid := range []string{"conv-pinned", "conv-bare", "conv-gone"} {
		if err := store.Ensure(ctx, sid, sid); err != nil {
			t.Fatalf("Ensure %q: %v", sid, err)
		}
	}
	snapshot := PrimaryModelSelection(runner)
	if !snapshot.Set || snapshot.Provider != "openai" || snapshot.Model != "gpt-a" {
		t.Fatalf("the runner's published selection = %+v, want the first configured entry", snapshot)
	}
	save := func(sid, provider, model, effort string) {
		t.Helper()
		if _, err := store.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
			Provider: provider, Model: model, Effort: effort,
		}); err != nil {
			t.Fatalf("SaveSessionModelSelection %q: %v", sid, err)
		}
	}

	// Three writes back to back — the same millisecond in all likelihood,
	// which is the ordering the stamp itself has to make total.
	save("conv-pinned", "openai", "gpt-b", "high")
	save("conv-bare", "openai", "gpt-b", "")
	save("conv-gone", "openai", "gpt-gone", "")

	// The row wins, effort included: what the requests carry is what the
	// surface draws.
	if got := PrimaryModelStateForSession(runner, store, "conv-pinned"); got.Provider != "openai" || got.Model != "gpt-b" || got.Effort != "high" || !got.Set {
		t.Fatalf("state for a pinned conversation = %+v, want openai/gpt-b effort high", got)
	}
	if provider, model := PrimaryModelForSession(runner, store, "conv-pinned"); provider != "openai" || model != "gpt-b" {
		t.Fatalf("name for a pinned conversation = %q/%q, want openai/gpt-b", provider, model)
	}

	// An empty effort in the row means the requests carry none — not "the
	// model's configured effort", which the wire would have to add.
	if got := PrimaryModelStateForSession(runner, store, "conv-bare"); got.Model != "gpt-b" || got.Effort != "" {
		t.Fatalf("state for a conversation pinned without effort = %+v, want openai/gpt-b and no effort", got)
	}

	// A row the config no longer offers is not a row this reading can answer
	// with, and it is not adoptable either: the published selection answers.
	if got := PrimaryModelStateForSession(runner, store, "conv-gone"); got != snapshot {
		t.Fatalf("state for a conversation whose row is gone = %+v, want the published selection %+v", got, snapshot)
	}

	// A conversation that never ran and holds no row adopts the most
	// recently used model — and the newest row here is conv-gone's dangling
	// one, which adopts nothing, so the published selection answers.
	if err := store.Ensure(ctx, "conv-never-pinned", "conv-never-pinned"); err != nil {
		t.Fatalf("Ensure conv-never-pinned: %v", err)
	}
	if got := PrimaryModelStateForSession(runner, store, "conv-never-pinned"); got != snapshot {
		t.Fatalf("state for a fresh conversation over a dangling newest row = %+v, want the published selection %+v", got, snapshot)
	}

	// A session older than the model-state table — output, no row — runs on
	// the live configured default.
	if err := store.Ensure(ctx, "conv-legacy", "conv-legacy"); err != nil {
		t.Fatalf("Ensure conv-legacy: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('conv-legacy','assistant','visible','old answer',2)`); err != nil {
		t.Fatalf("seed conv-legacy's assistant row: %v", err)
	}
	configured, err := ConfiguredDefaultSelection(runner)
	if err != nil {
		t.Fatalf("ConfiguredDefaultSelection: %v", err)
	}
	if got := PrimaryModelStateForSession(runner, store, "conv-legacy"); got != configured {
		t.Fatalf("state for a legacy conversation = %+v, want the configured default %+v", got, configured)
	}

	// The distinction that matters: the pin moves, the legacy conversation
	// does not. It follows the live configuration, never whatever a /resume
	// of some other conversation left pinned on this runner.
	if err := runner.SetPrimaryModel("openai", "gpt-b", nil); err != nil {
		t.Fatalf("SetPrimaryModel: %v", err)
	}
	if got := PrimaryModelSelection(runner); got.Model != "gpt-b" {
		t.Fatalf("published selection after the pin = %+v, want openai/gpt-b", got)
	}
	if got := PrimaryModelStateForSession(runner, store, "conv-legacy"); got.Model != "gpt-a" {
		t.Fatalf("state for a legacy conversation after the pin moved = %+v, want the configured default openai/gpt-a", got)
	}

	// And a conversation that never ran follows the most recently used model:
	// conv-pinned re-saved — the same pair a /model re-selection writes — is
	// now the newest row, with its effort.
	save("conv-pinned", "openai", "gpt-b", "high")
	// Adopting a row adopts the configured row it resolves to, id included: a
	// row written before ids existed still names one (plan 261).
	adopted := PrimaryModelState{
		ModelID:  "llm-2",
		Provider: "openai", Model: "gpt-b", Effort: "high", Set: true,
	}
	if got := PrimaryModelStateForSession(runner, store, "conv-never-pinned"); got != adopted {
		t.Fatalf("state for a fresh conversation = %+v, want the most recently used %+v", got, adopted)
	}
	if pinned := PrimaryModelSelection(runner); adopted.Model == pinned.Model && adopted.Effort == pinned.Effort {
		t.Fatalf("the adopted model %+v must be distinguishable from the pin %+v", adopted, pinned)
	}

	// An empty id reaches no session: the published selection answers.
	if got := PrimaryModelStateForSession(runner, store, ""); got != PrimaryModelSelection(runner) {
		t.Fatalf("state for an empty id = %+v, want the published selection %+v", got, PrimaryModelSelection(runner))
	}
}

// RowLessSessionModel is the one rule for a session with no stored row, so it
// must answer exactly what turn entry and the surfaces act on: the most
// recently used model for a conversation that never ran, the live configured
// default for one older than the table, and nothing at all when the caller has
// to resolve the row itself or fall back.
func TestRowLessSessionModelMirrorsTurnEntry(t *testing.T) {
	runner, store := newSessionRoutingRunner(t, nil)
	ctx := context.Background()

	// The "most recently used" source: another conversation that chose gpt-b.
	if err := store.Ensure(ctx, "used-b", "used-b"); err != nil {
		t.Fatalf("Ensure used-b: %v", err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "used-b", state.SessionModelSelection{Provider: "openai", Model: "gpt-b", Effort: "high"}); err != nil {
		t.Fatalf("save used-b's row: %v", err)
	}

	// A conversation that never ran adopts the most recently used model, and
	// with it the configured row that model is.
	if err := store.Ensure(ctx, "fresh", "fresh"); err != nil {
		t.Fatalf("Ensure fresh: %v", err)
	}
	if got := RowLessSessionModel(runner, store, "fresh"); got != (PrimaryModelState{
		ModelID:  "llm-2",
		Provider: "openai", Model: "gpt-b", Effort: "high", Set: true,
	}) {
		t.Fatalf("row-less rule for a fresh conversation = %+v, want the most recently used openai/gpt-b/high", got)
	}

	// An older session with no row runs on the live configured default.
	if err := store.Ensure(ctx, "legacy", "legacy"); err != nil {
		t.Fatalf("Ensure legacy: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('legacy','assistant','visible','old answer',2)`); err != nil {
		t.Fatalf("seed legacy's assistant row: %v", err)
	}
	configured, err := ConfiguredDefaultSelection(runner)
	if err != nil {
		t.Fatalf("ConfiguredDefaultSelection: %v", err)
	}
	if got := RowLessSessionModel(runner, store, "legacy"); got != configured {
		t.Fatalf("row-less rule for a legacy session = %+v, want the configured default %+v", got, configured)
	}

	// Outside the D8 scope the rule answers nothing, so the caller keeps the
	// configuration default and writes no row.
	if err := store.Ensure(ctx, "fire", "fire"); err != nil {
		t.Fatalf("Ensure fire: %v", err)
	}
	if err := store.SetSessionSource(ctx, "fire", state.SessionSourceCron); err != nil {
		t.Fatalf("SetSessionSource fire: %v", err)
	}
	if got := RowLessSessionModel(runner, store, "fire"); got.Set {
		t.Fatalf("row-less rule for a scheduled fire = %+v, want the zero state", got)
	}

	// A session that holds a row is the caller's to resolve, not this rule's.
	if got := RowLessSessionModel(runner, store, "used-b"); got.Set {
		t.Fatalf("row-less rule for a session with a row = %+v, want the zero state", got)
	}

	// Nothing to read: no id, or no store.
	if got := RowLessSessionModel(runner, store, ""); got.Set {
		t.Fatalf("row-less rule for an empty id = %+v, want the zero state", got)
	}
	if got := RowLessSessionModel(runner, nil, "fresh"); got.Set {
		t.Fatalf("row-less rule without a store = %+v, want the zero state", got)
	}
}

// TestSessionModelRowFallsBackWhenItsRowIsGone pins plan 261's fifth item: a
// session row names the configured row the user picked, so a row the model page
// has since deleted must not end the conversation's model — the provider+model
// pair the same row still carries answers, and what answers says which row it
// is now.
func TestSessionModelRowFallsBackWhenItsRowIsGone(t *testing.T) {
	runner, store := newSessionRoutingRunner(t, nil)
	ctx := context.Background()
	surviving := "llm-2"

	if err := store.Ensure(ctx, "deleted-id", "deleted-id"); err != nil {
		t.Fatalf("Ensure deleted-id: %v", err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "deleted-id", state.SessionModelSelection{
		ModelID: "llm-row-the-page-deleted", Provider: "openai", Model: "gpt-b", Effort: "low",
	}); err != nil {
		t.Fatalf("save deleted-id's row: %v", err)
	}
	got := PrimaryModelStateForSession(runner, store, "deleted-id")
	if got != (PrimaryModelState{ModelID: surviving, Provider: "openai", Model: "gpt-b", Effort: "low", Set: true}) {
		t.Fatalf("state for a session whose row id was deleted = %+v, want the pair's row %q", got, surviving)
	}

	// An id with no pair to fall back to stays unanswerable: nothing invents a
	// model the configuration does not hold.
	if err := store.Ensure(ctx, "deleted-both", "deleted-both"); err != nil {
		t.Fatalf("Ensure deleted-both: %v", err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "deleted-both", state.SessionModelSelection{
		ModelID: "llm-row-the-page-deleted", Provider: "openai", Model: "gpt-gone",
	}); err != nil {
		t.Fatalf("save deleted-both's row: %v", err)
	}
	if _, ok := sessionModelRowState(runner, store, "deleted-both"); ok {
		t.Fatal("a row whose id and pair are both gone must not answer as a row")
	}
}

// openCodeCall is one request a client built by NewLLMFromYAML made to the
// fake OpenCode gateway.
type openCodeCall struct {
	Path   string
	Auth   string
	Agent  string
	Header http.Header
}

// openCodeGateway stands in for https://opencode.ai/inference. It records what
// the client sent and answers with an empty event stream, which is enough for
// every client to return: these tests assert on the request, not the answer.
func openCodeGateway(t *testing.T) (*httptest.Server, func() []openCodeCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []openCodeCall
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, openCodeCall{
			Path:   r.URL.Path,
			Auth:   r.Header.Get("Authorization"),
			Agent:  r.Header.Get("User-Agent"),
			Header: r.Header.Clone(),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []openCodeCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]openCodeCall(nil), calls...)
	}
}

// runOpenCodeClient builds the client and makes one call, which the gateway
// records. Execute is expected to fail against the empty stream; the request it
// produced is the point.
func runOpenCodeClient(t *testing.T, cfg *LLMProviderYAML) {
	t.Helper()
	client, err := NewLLMFromYAML(cfg)
	if err != nil {
		t.Fatalf("NewLLMFromYAML(%s/%s) error = %v", cfg.Provider, cfg.Model, err)
	}
	if client == nil {
		t.Fatalf("NewLLMFromYAML(%s/%s) returned no client", cfg.Provider, cfg.Model)
	}
	if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Logf("Execute(%s/%s) error (expected on an empty stream): %v", cfg.Provider, cfg.Model, err)
	}
}

// TestNewLLMFromYAMLOpenCodeRoutesByProtocol pins the base-URL contract: the
// model decides the protocol, the protocol decides the client, and each client
// appends its own path suffix to the base URL it is given. The two models that
// flip between surfaces (qwen3.8-max, minimax-m3) are the reason the provider
// is part of the decision.
// A runner with nothing to run a turn on says where a model comes from: the
// surfaces print this error verbatim (owner 2026-11-07, plan 268 revision).
func TestRunnerLoadPointsAtTheModelsPageWhenThereIsNoModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FORBRAIN_HOME", home)
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := &appcfg.Root{Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true},
	}}}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: state.NewSessionStore(db, "main")}).WithConfig(cfg), FileResolver: PathResolver{}}
	err = r.Load()
	if err == nil {
		t.Fatal("Load with no model succeeded, want an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "model is not configured") || !strings.Contains(msg, "Settings › Models") || !strings.Contains(msg, "/connect") {
		t.Fatalf("error = %q, want the missing model and where to add one", msg)
	}
}

// A model row without a key keeps its own sentence and gains the same pointer.
func TestAddModelSetupHintCoversAMissingKey(t *testing.T) {
	_, err := NewLLMFromYAML(&LLMProviderYAML{Provider: "openai", Model: "gpt-5", BaseURL: "https://api.example/v1"})
	if err == nil {
		t.Fatal("NewLLMFromYAML accepted a model with no key")
	}
	if !strings.Contains(err.Error(), "llm api_key is required for provider openai") {
		t.Fatalf("constructor error = %q, want its own sentence", err)
	}
	hinted := addModelSetupHint(err)
	if !strings.Contains(hinted.Error(), "Settings › Models") {
		t.Fatalf("hinted error = %q, want the models-page pointer", hinted)
	}
	// Anything else is left alone.
	plain := errors.New("database refused")
	if got := addModelSetupHint(plain); got != plain {
		t.Fatalf("addModelSetupHint(%v) = %v, want it untouched", plain, got)
	}
}

func TestNewLLMFromYAMLOpenCodeRoutesByProtocol(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "")
	for _, tc := range []struct {
		name     string
		provider string
		model    string
		apiKey   string
		wantPath string
	}{
		{name: "free go model speaks chat completions", provider: "opencode-go", model: "beam-free", apiKey: "sk-test", wantPath: "/go/openai/v1/chat/completions"},
		{name: "gpt family speaks responses", provider: "opencode", model: "gpt-5.6-luna", apiKey: "sk-test", wantPath: "/openai/v1/responses"},
		{name: "grok family speaks responses", provider: "opencode", model: "grok-4.7", apiKey: "sk-test", wantPath: "/openai/v1/responses"},
		{name: "claude family speaks anthropic", provider: "opencode", model: "claude-sonnet-5", apiKey: "sk-test", wantPath: "/anthropic/v1/messages"},
		{name: "gemini family speaks google", provider: "opencode", model: "gemini-4-flash", apiKey: "sk-test", wantPath: "/google/v1beta/models/gemini-4-flash:streamGenerateContent"},
		{name: "qwen3.8-max is chat completions on console", provider: "opencode", model: "qwen3.8-max", apiKey: "sk-test", wantPath: "/openai/v1/chat/completions"},
		{name: "qwen3.8-max is anthropic on the go subscription", provider: "opencode-go", model: "qwen3.8-max", apiKey: "sk-test", wantPath: "/go/anthropic/v1/messages"},
		{name: "minimax-m3 is chat completions on console", provider: "opencode", model: "minimax-m3", apiKey: "sk-test", wantPath: "/openai/v1/chat/completions"},
		{name: "minimax-m3 is anthropic on the go subscription", provider: "opencode-go", model: "minimax-m3", apiKey: "sk-test", wantPath: "/go/anthropic/v1/messages"},
		{name: "go chat completions carries the subscription segment", provider: "opencode-go", model: "glm-5.3", apiKey: "sk-test", wantPath: "/go/openai/v1/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FOREBRAIN_HOME", t.TempDir())
			srv, calls := openCodeGateway(t)
			runOpenCodeClient(t, &LLMProviderYAML{
				Provider: tc.provider,
				Model:    tc.model,
				APIKey:   tc.apiKey,
				BaseURL:  srv.URL,
			})
			got := calls()
			if len(got) != 1 {
				t.Fatalf("requests = %d, want 1: %+v", len(got), got)
			}
			if got[0].Path != tc.wantPath {
				t.Fatalf("request path = %q, want %q", got[0].Path, tc.wantPath)
			}
			// The transport is the only thing that stamps this identity, and
			// OpenCode's Go subscription admits third-party clients by it — on
			// every protocol, including responses.
			//
			// The responses client blanks the User-Agent by default (that is how
			// the ChatGPT/Codex path keeps the SDK's identity off the wire), so
			// this assertion is also the end-to-end proof that the OpenCode
			// transport's claim survives the responses chain intact.
			if got[0].Agent == "" || !strings.HasPrefix(got[0].Agent, "forebrain-harness/") {
				t.Fatalf("User-Agent = %q, want forebrain-harness/<version>", got[0].Agent)
			}
			if wantAuth := "Bearer " + tc.apiKey; got[0].Auth != wantAuth {
				t.Fatalf("Authorization = %q, want %q", got[0].Auth, wantAuth)
			}
		})
	}
}

// TestNewLLMFromYAMLAPIPathNamesTheProtocol pins the third format a model
// service can carry: a stored "/v1/messages" asks for the Anthropic Messages
// client, on a provider that is not itself an Anthropic one. The path is a
// protocol marker, not a URL — the Messages client appends the endpoint to the
// base URL — so the request must reach the base URL's own /v1/messages with
// Anthropic's headers, not a Chat Completions body rewritten onto that path.
func TestNewLLMFromYAMLAPIPathNamesTheProtocol(t *testing.T) {
	for _, tc := range []struct {
		name        string
		apiPath     string
		wantPath    string
		wantAnthrop bool
	}{
		{name: "messages path speaks anthropic", apiPath: "/v1/messages", wantPath: "/v1/messages", wantAnthrop: true},
		{name: "messages path tolerates a trailing slash", apiPath: "/v1/messages/", wantPath: "/v1/messages", wantAnthrop: true},
		{name: "chat path stays chat completions", apiPath: "/chat/completions", wantPath: "/chat/completions", wantAnthrop: false},
		{name: "responses path stays responses", apiPath: "/responses", wantPath: "/responses", wantAnthrop: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A server per case: a client retries a failed stream, and the
			// question here is what the first request looked like.
			srv, calls := openCodeGateway(t)
			runOpenCodeClient(t, &LLMProviderYAML{
				Provider: "deepseek",
				Model:    "deepseek-chat",
				APIKey:   "sk-test",
				BaseURL:  srv.URL,
				APIPath:  tc.apiPath,
			})

			got := calls()
			if len(got) == 0 {
				t.Fatal("no request reached the server")
			}
			if got[0].Path != tc.wantPath {
				t.Fatalf("request path = %q, want %q", got[0].Path, tc.wantPath)
			}
			// The two clients authenticate differently, which is what tells
			// them apart on a path both would otherwise produce.
			isAnthropic := got[0].Header.Get("anthropic-version") != ""
			if isAnthropic != tc.wantAnthrop {
				t.Fatalf("anthropic-version = %q, want anthropic client: %v", got[0].Header.Get("anthropic-version"), tc.wantAnthrop)
			}
		})
	}
}

// TestNewLLMFromYAMLOpenCodeCredentialChain pins the order a credential is
// taken in, because three different login surfaces write different things: an
// api_key (possibly an ${ENV} reference), OPENCODE_API_KEY and the opencode.json
// the device-code login writes. Nothing is sent anonymously.
func TestNewLLMFromYAMLOpenCodeCredentialChain(t *testing.T) {
	const paidModel = "deepseek-v4-pro"
	t.Run("paid model without any credential fails loudly", func(t *testing.T) {
		t.Setenv("FOREBRAIN_HOME", t.TempDir())
		t.Setenv("OPENCODE_API_KEY", "")
		_, err := NewLLMFromYAML(&LLMProviderYAML{Provider: "opencode", Model: paidModel, BaseURL: "https://opencode.ai/inference"})
		if err == nil {
			t.Fatal("NewLLMFromYAML accepted a paid OpenCode model with no credential")
		}
		if !strings.Contains(err.Error(), "OPENCODE_API_KEY") || !strings.Contains(err.Error(), "/connect") {
			t.Fatalf("error = %v, want it to name the credential and /connect", err)
		}
	})
	t.Run("environment key", func(t *testing.T) {
		t.Setenv("FOREBRAIN_HOME", t.TempDir())
		t.Setenv("OPENCODE_API_KEY", "sk-env")
		srv, calls := openCodeGateway(t)
		runOpenCodeClient(t, &LLMProviderYAML{Provider: "opencode-go", Model: paidModel, BaseURL: srv.URL})
		got := calls()
		if len(got) != 1 || got[0].Auth != "Bearer sk-env" {
			t.Fatalf("requests = %+v, want one with Bearer sk-env", got)
		}
	})
	t.Run("config key wins over the environment", func(t *testing.T) {
		t.Setenv("FOREBRAIN_HOME", t.TempDir())
		t.Setenv("OPENCODE_API_KEY", "sk-env")
		srv, calls := openCodeGateway(t)
		// The row's key is the plaintext the model table holds; a ${ENV}
		// reference is expanded by the loader, never here (plans 262, 268).
		runOpenCodeClient(t, &LLMProviderYAML{Provider: "opencode", Model: paidModel, APIKey: "sk-config", BaseURL: srv.URL})
		got := calls()
		if len(got) != 1 || got[0].Auth != "Bearer sk-config" {
			t.Fatalf("requests = %+v, want one with Bearer sk-config", got)
		}
	})
	t.Run("login file", func(t *testing.T) {
		homeRoot := t.TempDir()
		t.Setenv("FOREBRAIN_HOME", homeRoot)
		t.Setenv("OPENCODE_API_KEY", "")
		path := opencode.DefaultPath(homeRoot)
		if err := opencode.Save(path, opencode.Credentials{
			AccessToken:  "access-token",
			RefreshToken: "refresh-token",
			ExpiresAt:    time.Now().Add(2 * time.Hour),
		}); err != nil {
			t.Fatalf("Save: %v", err)
		}
		srv, calls := openCodeGateway(t)
		runOpenCodeClient(t, &LLMProviderYAML{Provider: "opencode-go", Model: paidModel, BaseURL: srv.URL})
		got := calls()
		if len(got) != 1 || got[0].Auth != "Bearer access-token" {
			t.Fatalf("requests = %+v, want one with the logged-in access token", got)
		}
	})
	// The free models need a login with a Go or Go Plus subscription like the
	// rest: nothing stands in for a missing credential.
	t.Run("free model without any credential fails loudly too", func(t *testing.T) {
		t.Setenv("FOREBRAIN_HOME", t.TempDir())
		t.Setenv("OPENCODE_API_KEY", "")
		_, err := NewLLMFromYAML(&LLMProviderYAML{Provider: "opencode-go", Model: "beam-free", BaseURL: "https://opencode.ai/inference/go"})
		if err == nil {
			t.Fatal("NewLLMFromYAML accepted a free OpenCode model with no credential")
		}
		if !strings.Contains(err.Error(), "OPENCODE_API_KEY") || !strings.Contains(err.Error(), "/connect") {
			t.Fatalf("error = %v, want it to name the credential and /connect", err)
		}
	})
}

// TestOpenCodeLoginTokenIsWhatLeavesAfterConnect is the end-to-end shape of the
// reported 401: a login-backed model row configured with no api_key must reach
// the wire with the opencode.json login. The row is the whole configuration of a
// model now (plan 315: the table is the only provider store), and the client's
// credential resolution is the production one.
func TestOpenCodeLoginTokenIsWhatLeavesAfterConnect(t *testing.T) {
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	t.Setenv("OPENCODE_API_KEY", "")
	if err := opencode.Save(opencode.DefaultPath(os.Getenv("FOREBRAIN_HOME")), opencode.Credentials{
		AccessToken:  "access-token",
		RefreshToken: "refresh-token",
		ExpiresAt:    time.Now().Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("save OpenCode login: %v", err)
	}

	entry := appcfg.AgentLLMProviderConfig{
		Provider: "opencode-go",
		Model:    "minimax-m3.1-flash-free",
		BaseURL:  "https://opencode.ai/inference/go",
	}
	srv, calls := openCodeGateway(t)
	runOpenCodeClient(t, &LLMProviderYAML{
		Provider: entry.Provider,
		Model:    entry.Model,
		APIKey:   entry.APIKey,
		BaseURL:  srv.URL,
	})
	got := calls()
	if len(got) != 1 {
		t.Fatalf("requests = %+v, want exactly 1", got)
	}
	if got[0].Auth != "Bearer access-token" {
		t.Fatalf("Authorization = %q, want the OpenCode login token", got[0].Auth)
	}
}

// TestNewLLMFromYAMLOpenCodeHonorsConfiguredRoot keeps the proxy-mirror case
// working: a user who points base_url at their own gateway keeps that root,
// with the protocol path appended under it.
func TestNewLLMFromYAMLOpenCodeHonorsConfiguredRoot(t *testing.T) {
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	t.Setenv("OPENCODE_API_KEY", "sk-test")
	srv, calls := openCodeGateway(t)
	runOpenCodeClient(t, &LLMProviderYAML{
		Provider: "opencode",
		Model:    "deepseek-v4-pro",
		BaseURL:  srv.URL + "/mirror",
	})
	got := calls()
	if len(got) != 1 || got[0].Path != "/mirror/openai/v1/chat/completions" {
		t.Fatalf("requests = %+v, want a call under the configured /mirror root", got)
	}
}

// TestProviderInferenceIgnoresLoginBackedProviders pins the one thing the
// reference rows for the login-backed surfaces must not break: a bare model id
// whose name is shared (glm-5.3 is served by zhipuai and listed by both
// OpenCode surfaces) still infers the static provider. Counting the account
// catalog's rows would make every such id ambiguous and answer nothing.
func TestProviderInferenceIgnoresLoginBackedProviders(t *testing.T) {
	data, err := llm.RepoModelsJSONForTest()
	if err != nil {
		t.Fatal(err)
	}
	cat, err := llm.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() { llm.SetGlobalCatalogForTest(cat) })

	// The ambiguity has to be real, or the test proves nothing.
	owners := map[string]bool{}
	for _, m := range llm.AllModels() {
		if strings.EqualFold(strings.TrimSpace(m.APIModel), "glm-5.3") {
			owners[m.Provider] = true
		}
	}
	for _, provider := range []string{"zhipuai", "opencode", "opencode-go"} {
		if !owners[provider] {
			t.Fatalf("catalog no longer lists %s/glm-5.3 (owners=%v)", provider, owners)
		}
	}

	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3"}), Agents: appcfg.AgentsSection{
		Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		},
	}}
	if got := ProviderForAgentModel(cfg, "main", "glm-5.3"); got != "zhipuai" {
		t.Fatalf("ProviderForAgentModel(glm-5.3) = %q, want zhipuai", got)
	}
	// A model only a login-backed surface carries cannot be inferred at all.
	if got := ProviderForAgentModel(cfg, "main", "kimi-k3"); got != "" {
		t.Fatalf("ProviderForAgentModel(kimi-k3) = %q, want empty (opencode-only id)", got)
	}
}

// An empty model selector is the default model: default_model when main names
// one, otherwise the first row. A subagent type without a row of its own
// inherits main's default through the same read, and a reference nothing
// resolves to falls back rather than failing (plan 315).
func TestResolveAgentProviderEmptySelectorUsesDefaultModel(t *testing.T) {
	first := appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"}
	second := appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v4"}
	newCfg := func(defaultModel string) *appcfg.Root {
		return &appcfg.Root{LLMModels: modelRowsForTest(first, second), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: defaultModel},
		}}}
	}

	got, err := resolveAgentProvider(newCfg(""), "main", modelSelector{})
	if err != nil || got.Model != first.Model {
		t.Fatalf("absent default_model = %s/%v, want first entry %s", got.Provider, err, first.Model)
	}
	got, err = resolveAgentProvider(newCfg("llm-2"), "main", modelSelector{})
	if err != nil || got.Provider != second.Provider || got.Model != second.Model {
		t.Fatalf("default_model = %s/%v, want the row llm-2 deepseek/deepseek-v4", got.Provider, err)
	}
	// A provider-less type definition inherits main's default, so background
	// and user-session subagents read the same "default".
	got, err = resolveAgentProvider(newCfg("llm-2"), "goal-evaluator", modelSelector{})
	if err != nil || got.Model != second.Model {
		t.Fatalf("type inheritance = %s/%v, want main's default deepseek-v4", got.Model, err)
	}
	// A default_model naming nothing — a deleted row, or a legacy label — is
	// skipped: the install runs on the next choice instead of refusing.
	got, err = resolveAgentProvider(newCfg("deepseek/gone"), "main", modelSelector{})
	if err != nil || got.Model != first.Model {
		t.Fatalf("dangling default_model = %s/%v, want the fall-back to %s", got.Provider, err, first.Model)
	}
	got, err = resolveAgentProvider(newCfg("llm-gone"), "main", modelSelector{})
	if err != nil || got.Model != first.Model {
		t.Fatalf("dangling row id = %s/%v, want the fall-back to %s", got.Provider, err, first.Model)
	}
	// With nothing configured at all the answer is the one "this feature is
	// off" error.
	empty := &appcfg.Root{Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{"main": {Primary: true}}}}
	if _, err := resolveAgentProvider(empty, "main", modelSelector{}); !errors.Is(err, errModelNotConfigured) {
		t.Fatalf("empty install error = %v, want errModelNotConfigured", err)
	}
}

// The background memory pipeline resolves its default the same way the
// primary path does: default_model when set, otherwise the first entry.
func TestResolveMemoryLLMProviderUsesDefaultModel(t *testing.T) {
	first := appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"}
	second := appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-v4"}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(first, second), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "deepseek/deepseek-v4"},
	}}}
	got := resolveMemoryLLMProvider(cfg, "main", "")
	if got == nil || got.Provider != "deepseek" || got.Model != "deepseek-v4" {
		t.Fatalf("memory default = %+v, want deepseek/deepseek-v4", got)
	}
	main := cfg.Agents.Definitions["main"]
	main.DefaultModel = ""
	cfg.Agents.Definitions["main"] = main
	got = resolveMemoryLLMProvider(cfg, "main", "")
	if got == nil || got.Model != "gpt-4o" {
		t.Fatalf("memory default absent = %+v, want first entry gpt-4o", got)
	}
}

// The new-session default: a conversation with no row adopts the agent's most
// recently used model as its own row on its first message; an older session
// with messages but no row keeps the configuration default for this turn and
// gets that model written as its row (D9a); a session outside the scope
// (scheduled fire) adopts and writes nothing.
func TestNewSessionModelAdoptionAtRunEntry(t *testing.T) {
	ctx := context.Background()
	rec := &recordingSessionLLM{}
	r, store := newSessionRoutingRunner(t, rec)

	// The "most recently used" source: another conversation that chose gpt-b.
	if err := store.Ensure(ctx, "used-b", "used-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "used-b", state.SessionModelSelection{Provider: "openai", Model: "gpt-b", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	// A fresh conversation: exists, holds no message, has no row.
	if err := store.Ensure(ctx, "fresh", "fresh"); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Run(llm.WithAgentSessionID(ctx, "fresh"), "hello"); err != nil {
		t.Fatalf("Run(fresh): %v", err)
	}
	if got := builtSnapshot(rec); len(got) != 1 || got[0] != "openai/gpt-b/high" {
		t.Fatalf("fresh session ran on %v, want the most recently used openai/gpt-b/high", got)
	}
	row, ok, err := store.SessionModelSelection(ctx, "fresh")
	if err != nil || !ok {
		t.Fatalf("fresh session row after first message: ok=%v err=%v", ok, err)
	}
	if row.Provider != "openai" || row.Model != "gpt-b" || row.Effort != "high" {
		t.Fatalf("fresh session row = %+v, want openai/gpt-b/high adopted as its own", row)
	}

	// D9a: a session older than the table — it has messages, no row. This
	// turn still runs on the configuration default (gpt-a, the first entry)
	// and the turn writes that model as its row.
	if err := store.Ensure(ctx, "legacy", "legacy"); err != nil {
		t.Fatal(err)
	}
	// A legacy session has model output but no row. (The user row alone
	// would not make it legacy: surfaces persist the current turn's user
	// message before the run entry, so only non-user rows count.)
	if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('legacy','user','visible','old turn',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('legacy','assistant','visible','old answer',2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(llm.WithAgentSessionID(ctx, "legacy"), "hello again"); err != nil {
		t.Fatalf("Run(legacy): %v", err)
	}
	if got := builtSnapshot(rec); len(got) != 2 || got[1] != "openai/gpt-a/" {
		t.Fatalf("legacy session ran on %v, want the configuration default openai/gpt-a", got)
	}
	row, ok, err = store.SessionModelSelection(ctx, "legacy")
	if err != nil || !ok {
		t.Fatalf("legacy session row after its turn: ok=%v err=%v", ok, err)
	}
	if row.Provider != "openai" || row.Model != "gpt-a" {
		t.Fatalf("legacy session row = %+v, want openai/gpt-a (what it actually ran on)", row)
	}
}

// A derived default never refuses anything: when the newest row's model is no
// longer configured, a new session silently falls back to the configuration
// default — the refusal is reserved for a model the user explicitly chose
// (TestRunContentRefusesStaleSessionModelRow).
func TestNewSessionFallsBackWhenLatestUnresolvable(t *testing.T) {
	ctx := context.Background()
	rec := &recordingSessionLLM{}
	r, store := newSessionRoutingRunner(t, rec)

	if err := store.Ensure(ctx, "gone", "gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "gone", state.SessionModelSelection{Provider: "openai", Model: "gpt-gone"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Ensure(ctx, "fresh", "fresh"); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Run(llm.WithAgentSessionID(ctx, "fresh"), "hello"); err != nil {
		t.Fatalf("Run(fresh) with an unresolvable newest row: %v", err)
	}
	// "-" is the recorder's "no carried selection": nothing was adopted, so
	// the turn routes on the runner's published default (gpt-a, the first
	// configured entry) exactly as before — no error, no substitution.
	if got := builtSnapshot(rec); len(got) != 1 || got[0] != "-" {
		t.Fatalf("fresh session ran on %v, want no carried selection (runner default)", got)
	}
	if _, ok, err := store.SessionModelSelection(ctx, "fresh"); err != nil || ok {
		t.Fatalf("fresh session row: ok=%v err=%v, want none (nothing resolvable to adopt)", ok, err)
	}
	// NewSessionModel itself answers zero for an unresolvable newest row.
	if got := NewSessionModel(r, store); got.Set {
		t.Fatalf("NewSessionModel = %+v, want the zero state", got)
	}
}

// Sessions outside the D8 scope adopt nothing and keep nothing fresh: a
// scheduled fire's turn neither adopts the most recently used model nor
// writes a row, so it never becomes anyone's default.
func TestOutOfScopeSessionsAdoptAndTouchNothing(t *testing.T) {
	ctx := context.Background()
	rec := &recordingSessionLLM{}
	r, store := newSessionRoutingRunner(t, rec)

	if err := store.Ensure(ctx, "used-b", "used-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "used-b", state.SessionModelSelection{Provider: "openai", Model: "gpt-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd, source) VALUES('fire','main','fire',5,1,'/repo/s','cron')`); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Run(llm.WithAgentSessionID(ctx, "fire"), "tick"); err != nil {
		t.Fatalf("Run(fire): %v", err)
	}
	// No carried selection: the fire routes on the runner's configuration
	// default as it always did, and adopts nothing.
	if got := builtSnapshot(rec); len(got) != 1 || got[0] != "-" {
		t.Fatalf("scheduled fire ran on %v, want no carried selection", got)
	}
	if _, ok, err := store.SessionModelSelection(ctx, "fire"); err != nil || ok {
		t.Fatalf("scheduled fire row: ok=%v err=%v, want none", ok, err)
	}
	// The fire's turn did not refresh the conversation row either.
	sel, ok, err := store.LatestSessionModelSelection(ctx)
	if err != nil || !ok || sel.Model != "gpt-b" {
		t.Fatalf("latest after the fire = %+v ok=%v err=%v, want unchanged gpt-b", sel, ok, err)
	}
}

// A turn on a stored row refreshes it, making that session the most recently
// used one — the every-turn half of the same rule (B5 scenario iii).
func TestTurnOnStoredRowRefreshesRecency(t *testing.T) {
	ctx := context.Background()
	rec := &recordingSessionLLM{}
	r, store := newSessionRoutingRunner(t, rec)

	for _, sid := range []string{"a-first", "b-second"} {
		if err := store.Ensure(ctx, sid, sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SaveSessionModelSelection(ctx, "a-first", state.SessionModelSelection{Provider: "openai", Model: "gpt-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSessionModelSelection(ctx, "b-second", state.SessionModelSelection{Provider: "openai", Model: "gpt-b"}); err != nil {
		t.Fatal(err)
	}
	// Run the older one: its row must become the newest.
	if _, err := r.Run(llm.WithAgentSessionID(ctx, "a-first"), "hello"); err != nil {
		t.Fatalf("Run(a-first): %v", err)
	}
	sel, ok, err := store.LatestSessionModelSelection(ctx)
	if err != nil || !ok || !strings.Contains(sel.Model, "gpt") || sel.Model != "gpt-a" {
		t.Fatalf("latest after a-first's turn = %+v ok=%v err=%v, want gpt-a refreshed to the top", sel, ok, err)
	}
	// And the reading surfaces share: NewSessionModel answers the refreshed row.
	if got := NewSessionModel(r, store); !got.Set || got.Model != "gpt-a" {
		t.Fatalf("NewSessionModel = %+v, want gpt-a after its session's turn", got)
	}
}

// TestPublishContextBudget pins the numbers of the turn-end record the engine
// files for a conversation — the row every surface's reload reads and the
// broadcast every footer's final refresh follows, inherited unchanged from the
// socket payload the gateway used to build itself: a session whose last
// assistant response measured a known usage on a known model must yield this
// exact payload, and a session with nothing measured stays silent.
func TestPublishContextBudget(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureRunSessions(t, db, "session-1", "session-fresh")
	sess := state.NewSessionStore(db, "main")
	seedRun, err := (&state.RunStore{DB: db}).CreateRun(ctx, "session-1", "seed")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := sess.AppendStructuredMessageForRun(
		ctx, "session-1", seedRun.ID, "assistant", "answer", "msg-1",
		state.ContentPartsJSON(nil, "answer"), "glm-5.3",
		`{"input_tokens":150000,"output_tokens":2500}`, "", "", state.MessageExecTiming{},
	); err != nil {
		t.Fatalf("AppendStructuredMessageForRun: %v", err)
	}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	probe := &budgetEventProbe{}
	r := &Runner{Deps: (&Deps{SessionStore: sess}).WithConfig(cfg), Events: probe}

	if !PublishContextBudget(r, "run-1", "session-1") {
		t.Fatal("PublishContextBudget returned false for a measured session")
	}
	events := probe.budgetEvents()
	if len(events) != 1 {
		t.Fatalf("budget events = %d, want exactly one turn-end record", len(events))
	}
	if events[0].RunID != "run-1" || events[0].SessionID != "session-1" || events[0].Type != event.CompactEventBudgetUpdated {
		t.Fatalf("budget event routing = %+v", events[0])
	}
	payloads := probe.budgets()
	want := event.TokenBudgetUpdatedPayload{
		Model:                "glm-5.3",
		TokenUsage:           152500,
		PercentLeft:          83,
		ContextWindow:        1000000,
		EffectiveWindow:      1000000,
		AutoCompactThreshold: 900000,
	}
	if payloads[0] != want {
		t.Fatalf("budget payload = %+v, want %+v", payloads[0], want)
	}

	// A session with nothing measured has nothing to say: no record, no false
	// promise of one.
	if PublishContextBudget(r, "run-2", "session-fresh") {
		t.Fatal("PublishContextBudget returned true for an unmeasured session")
	}
	if got := probe.budgetEvents(); len(got) != 1 {
		t.Fatalf("budget events after the unmeasured call = %d, want still one", len(got))
	}
}

// CallingAgentContextBudget is context_budget's reading: the calling agent's
// own gauge, from the same math and the same measurement as the footer's
// ContextBudget — one source, so a model and the screen it sits beside cannot
// disagree.
func TestCallingAgentContextBudgetMatchesContextBudget(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureRunSessions(t, db, "session-1", "session-fresh")
	sess := state.NewSessionStore(db, "main")
	seedRun, err := (&state.RunStore{DB: db}).CreateRun(ctx, "session-1", "seed")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := sess.AppendStructuredMessageForRun(
		ctx, "session-1", seedRun.ID, "assistant", "answer", "msg-1",
		state.ContentPartsJSON(nil, "answer"), "glm-5.3",
		`{"input_tokens":150000,"output_tokens":2500}`, "", "", state.MessageExecTiming{},
	); err != nil {
		t.Fatalf("AppendStructuredMessageForRun: %v", err)
	}
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}},
	}
	r := &Runner{Deps: (&Deps{SessionStore: sess}).WithConfig(cfg)}

	usage, ok := ContextOccupancy(ctx, sess, "session-1", llm.EstimatorFor("zhipuai", "glm-5.3"))
	if !ok || usage != 152500 {
		t.Fatalf("ContextOccupancy = %d, %v; want the measured 152500", usage, ok)
	}
	// A turn carries its selection in the context and has its row stored; both
	// resolutions must name the same model.
	sel := state.SessionModelSelection{ModelID: "llm-1", Provider: "zhipuai", Model: "glm-5.3"}
	for _, sid := range []string{"session-1", "session-fresh"} {
		if _, err := sess.SaveSessionModelSelection(ctx, sid, sel); err != nil {
			t.Fatalf("SaveSessionModelSelection(%s): %v", sid, err)
		}
	}
	carried := PrimaryModelState{ModelID: sel.ModelID, Provider: sel.Provider, Model: sel.Model}

	callCtx := WithSessionModelSelection(llm.WithAgentSessionID(ctx, "session-1"), carried)
	got, ok := CallingAgentContextBudget(r, callCtx)
	if !ok {
		t.Fatal("CallingAgentContextBudget returned false for a measured session")
	}
	want, ok := ContextBudget(r, "session-1", nil, usage)
	if !ok {
		t.Fatal("ContextBudget returned false for the same session")
	}
	if got != want {
		t.Fatalf("calling-agent gauge = %+v, want the footer's %+v", got, want)
	}
	if got.TokenUsage != 152500 || got.PercentLeft != 83 || got.ContextWindow != 1000000 {
		t.Fatalf("gauge = %+v, want 152500 used of 1000000 at 83%% left", got)
	}

	// A session with nothing measured yet is a fresh context: the whole window,
	// nothing used — not an error and not a zero window.
	freshCtx := WithSessionModelSelection(llm.WithAgentSessionID(ctx, "session-fresh"), carried)
	fresh, ok := CallingAgentContextBudget(r, freshCtx)
	if !ok || fresh.TokenUsage != 0 || fresh.PercentLeft != 100 || fresh.ContextWindow != 1000000 {
		t.Fatalf("fresh context gauge = %+v, %v; want the whole 1M window at 100%%", fresh, ok)
	}

	// Nothing to read: no runner, no store, no bound session.
	if _, ok := CallingAgentContextBudget(nil, callCtx); ok {
		t.Fatal("CallingAgentContextBudget with no runner reported a gauge")
	}
	if _, ok := CallingAgentContextBudget(&Runner{Deps: &Deps{}}, callCtx); ok {
		t.Fatal("CallingAgentContextBudget with no session store reported a gauge")
	}
	if _, ok := CallingAgentContextBudget(r, WithSessionModelSelection(ctx, carried)); ok {
		t.Fatal("CallingAgentContextBudget with no bound session reported a gauge")
	}
}

// The rows the engine really writes: the assistant row is flushed with no usage
// when the response starts, and the response's own usage rides on the rows
// appended after it — here a tool result. The calling agent's gauge must read
// that measurement: anchored on an assistant row instead, it reports 0 used and
// 100% left while the footer, reading the same payload off the same usage,
// shows 85%.
func TestCallingAgentContextBudgetReadsTheStoredShape(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureRunSessions(t, db, "session-tools")
	sess := state.NewSessionStore(db, "main")
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, "session-tools", "seed")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// input 1834 + output 1143 + cache_read 131840 = 134817 measured.
	const measured = `{"input_tokens":1834,"output_tokens":1143,"cache_read_input_tokens":131840}`
	ask := llm.UserMessage(llm.Text("read the readme, then check the budget"))
	reply := llm.AssistantMessage([]llm.ContentPart{llm.Text("calling read_file")},
		llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"README.md"}`}})
	// The response starts: its row lands with no usage.
	if err := sess.AppendMessageSequenceForRun(ctx, "session-tools", run.ID,
		[]llm.Message{ask, reply}, "glm-5.3", ""); err != nil {
		t.Fatalf("append the response's opening rows: %v", err)
	}
	// The response ends: the tool result row it appends carries the usage.
	result := llm.ToolResultMessage("call-1", llm.Text(`{"ok":true,"bytes":4878}`))
	if err := sess.AppendMessageSequenceForRun(ctx, "session-tools", run.ID,
		[]llm.Message{ask, reply, result}, "glm-5.3", measured); err != nil {
		t.Fatalf("append the measured tool row: %v", err)
	}

	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.3", APIKey: "key", BaseURL: "https://example.invalid"}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}},
	}
	r := &Runner{Deps: (&Deps{SessionStore: sess}).WithConfig(cfg)}
	if _, err := sess.SaveSessionModelSelection(ctx, "session-tools", state.SessionModelSelection{
		ModelID: "llm-1", Provider: "zhipuai", Model: "glm-5.3",
	}); err != nil {
		t.Fatalf("SaveSessionModelSelection: %v", err)
	}
	callCtx := WithSessionModelSelection(llm.WithAgentSessionID(ctx, "session-tools"),
		PrimaryModelState{ModelID: "llm-1", Provider: "zhipuai", Model: "glm-5.3"})

	got, ok := CallingAgentContextBudget(r, callCtx)
	if !ok {
		t.Fatal("CallingAgentContextBudget returned false for a measured session")
	}
	if got.TokenUsage != 134817 || got.PercentLeft != 85 || got.ContextWindow != 1000000 {
		t.Fatalf("gauge = %+v, want 134817 used of 1000000 at 85%% left (the footer's own number)", got)
	}
	want, ok := ContextBudget(r, "session-tools", nil, 134817)
	if !ok || got != want {
		t.Fatalf("calling-agent gauge = %+v, want the footer's %+v", got, want)
	}
}

// --- office plan mode (plan 148) -----------------------------------------

func newPlanToolForTest(t *testing.T, name string) *llm.Tool {
	t.Helper()
	tl, err := llm.NewTool(name, "test tool", func(context.Context, *struct{}) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatalf("new tool %s: %v", name, err)
	}
	return tl
}

func allReminderText(msgs []llm.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(llm.TextContent(m.Parts...))
		b.WriteString("\n")
	}
	return b.String()
}

// seedPlanFile writes one plan file into the conversation's plans/ directory and
// records it as its own, returning its path.
func seedPlanFile(t *testing.T, home, sid, name, content string) string {
	t.Helper()
	if err := writeOwnedPlanFile(home, sid, name, content); err != nil {
		t.Fatalf("seedPlanFile: %v", err)
	}
	return filepath.Join(state.PlanDir("", home), name)
}

func TestOfficeAgentModeRequestHasNoExitPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "office-agent"
	setMode(t, home, sid, state.ModeAgent, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeOffice)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	tools := []*llm.Tool{newPlanToolForTest(t, "write_file"), newPlanToolForTest(t, "exit_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if hasToolNamed(inner.gotTools, "exit_plan_mode") {
		t.Fatalf("office agent mode must not offer exit_plan_mode, got %v", toolNames(inner.gotTools))
	}
	if !hasToolNamed(inner.gotTools, "write_file") {
		t.Fatalf("unrelated tool dropped: %v", toolNames(inner.gotTools))
	}
}

func TestOfficePlanModeRequestHasExitPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "office-plan"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeOffice)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	tools := []*llm.Tool{newPlanToolForTest(t, "write_file"), newPlanToolForTest(t, "exit_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("plan the report"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !hasToolNamed(inner.gotTools, "exit_plan_mode") {
		t.Fatalf("office plan mode must offer exit_plan_mode, got %v", toolNames(inner.gotTools))
	}
}

func TestOfficeModeReadFailureHidesExitPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "office-broken"
	// A directory where the mode file should be makes state.Get fail with a
	// read error rather than not-exist: the wrapper cannot prove plan mode,
	// so it must fail closed.
	if err := os.MkdirAll(filepath.Join(home, "state", "modes", sid+".json"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeOffice)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	tools := []*llm.Tool{newPlanToolForTest(t, "exit_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if hasToolNamed(inner.gotTools, "exit_plan_mode") {
		t.Fatalf("unreadable mode state must hide exit_plan_mode, got %v", toolNames(inner.gotTools))
	}
}

func TestOfficeEmptySessionIDHidesExitPlanMode(t *testing.T) {
	home := t.TempDir()

	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeOffice)
	tools := []*llm.Tool{newPlanToolForTest(t, "exit_plan_mode")}
	if _, err := w.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if hasToolNamed(inner.gotTools, "exit_plan_mode") {
		t.Fatalf("missing session id must hide exit_plan_mode, got %v", toolNames(inner.gotTools))
	}
}

// --- explicit skill turns (plan 368) --------------------------------------

// A turn that carries an explicit skill activation must not be offered
// enter_plan_mode: the user already chose the workflow, and plan mode would
// confine the skill's deliverable to one file under the state root.
func TestExplicitSkillTurnHidesEnterPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "skill-agent"
	setMode(t, home, sid, state.ModeAgent, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home, "")
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	ctx = WithExplicitSkillActivation(ctx, "audit", "<skill>body</skill>")
	tools := []*llm.Tool{newPlanToolForTest(t, "write_file"), newPlanToolForTest(t, "enter_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if hasToolNamed(inner.gotTools, "enter_plan_mode") {
		t.Fatalf("an explicit skill turn must not offer enter_plan_mode, tools offered: %v", toolNames(inner.gotTools))
	}
	if !hasToolNamed(inner.gotTools, "write_file") {
		t.Fatalf("unrelated tool dropped: %v", toolNames(inner.gotTools))
	}
}

// The negative control: an ordinary turn keeps the tool, so the test above
// cannot pass by the wrapper dropping the whole array.
func TestOrdinaryTurnKeepsEnterPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "ordinary-agent"
	setMode(t, home, sid, state.ModeAgent, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home, "")
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	tools := []*llm.Tool{newPlanToolForTest(t, "write_file"), newPlanToolForTest(t, "enter_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !hasToolNamed(inner.gotTools, "enter_plan_mode") {
		t.Fatalf("an ordinary turn must keep enter_plan_mode, tools offered: %v", toolNames(inner.gotTools))
	}
}

// A user who switched to plan mode and then invoked a skill still gets plan
// mode: the gate only closes the way in, never the way on.
func TestExplicitSkillTurnInPlanModeStillGetsTheReminder(t *testing.T) {
	home := t.TempDir()
	sid := "skill-plan"
	setMode(t, home, sid, state.ModePlan, 0)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home, "")
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	ctx = WithExplicitSkillActivation(ctx, "audit", "<skill>body</skill>")
	tools := []*llm.Tool{
		newPlanToolForTest(t, "write_file"),
		newPlanToolForTest(t, "enter_plan_mode"),
		newPlanToolForTest(t, "exit_plan_mode"),
	}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("plan it"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(allReminderText(inner.gotMsgs), "PLAN MODE ACTIVE") {
		t.Fatalf("plan mode must still get its reminder on an explicit skill turn, got:\n%s", allReminderText(inner.gotMsgs))
	}
	if !hasToolNamed(inner.gotTools, "exit_plan_mode") {
		t.Fatalf("plan mode must still offer exit_plan_mode, tools offered: %v", toolNames(inner.gotTools))
	}
}

// The gate sits above the fail-closed early returns, so it fires even when the
// mode state cannot be read. Placing it inside executeImplementationPhase
// instead would leave this path offering the tool.
func TestExplicitSkillGateAppliesWhenModeStateIsUnreadable(t *testing.T) {
	home := t.TempDir()
	sid := "skill-broken"
	// A directory where the mode file should be makes state.Get fail with a
	// read error rather than not-exist.
	if err := os.MkdirAll(filepath.Join(home, "state", "modes", sid+".json"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home, "")
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	ctx = WithExplicitSkillActivation(ctx, "audit", "<skill>body</skill>")
	tools := []*llm.Tool{newPlanToolForTest(t, "write_file"), newPlanToolForTest(t, "enter_plan_mode")}
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hello"))}, tools); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if hasToolNamed(inner.gotTools, "enter_plan_mode") {
		t.Fatalf("unreadable mode state on an explicit skill turn must not offer enter_plan_mode, tools offered: %v", toolNames(inner.gotTools))
	}
}

func TestOfficePlanPromptsGolden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "office_plan_prompts.golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var golden map[string]string
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	constants := map[string]string{
		"officeMainPlanFullFormat":         officeMainPlanFullFormat,
		"officeSubagentPlanFull":           officeSubagentPlanFull,
		"officeSubagentPlanSparseFormat":   officeSubagentPlanSparseFormat,
		"officeImplementationSparseFormat": officeImplementationSparseFormat,
	}
	if len(golden) != len(constants) {
		t.Fatalf("golden has %d keys, want %d", len(golden), len(constants))
	}
	for name, want := range constants {
		got, ok := golden[name]
		if !ok {
			t.Fatalf("golden missing key %s", name)
		}
		if got != want {
			t.Fatalf("constant %s drifted from the golden file", name)
		}
	}

	// Render every dimension the main full format parameterizes, so a wrong
	// %s order cannot pass the constant comparison above.
	planDir := filepath.Join("plans", "proj", "s1")
	planFile := filepath.Join(planDir, "q3-board-report.md")
	for _, planExists := range []bool{false, true} {
		for _, isReentry := range []bool{false, true} {
			exists := "(no plan file exists yet - create a NEW <descriptive-name>.md file, e.g. 'q3-board-report.md'. Do NOT name it plan.md)"
			if planExists {
				exists = fmt.Sprintf("(current plan file %s already has content - edit_file to refine it, or create a NEW .md file to start a fresh plan)", planFile)
			}
			reentry := ""
			if isReentry && planExists {
				reentry = `
## Re-entering Plan Mode

You are returning to plan mode after having previously exited it. A plan file exists from your previous planning state.

**Before proceeding with any new planning, you should:**
1. Read the existing plan file to understand what was previously planned
2. Evaluate the user's current request against that plan
3. Decide how to proceed:
   - **Different task**: If the user's request is for a different task, start fresh by creating a NEW plan file
   - **Same task, continuing**: If this is a continuation or refinement, modify the existing plan while cleaning up outdated sections
4. Always edit/create the plan file before calling exit_plan_mode

`
			}
			got := buildOfficePlanModeReminder(planDir, planFile, planExists, "full", isReentry, false)
			if want := fmt.Sprintf(officeMainPlanFullFormat, planDir, exists, reentry) + agent.SinglePlanModePrompt; got != want {
				t.Fatalf("office main full (exists=%v reentry=%v) mismatch", planExists, isReentry)
			}
		}
	}
	// Sparse main-agent text is the coding sparse text.
	if got, want := buildOfficePlanModeReminder(planDir, planFile, false, "sparse", false, false),
		buildPlanModeReminder(planDir, planFile, false, "sparse", false, false); got != want {
		t.Fatalf("office sparse main text must equal coding sparse: %q vs %q", got, want)
	}
	if got, want := buildOfficePlanModeReminder(planDir, planFile, true, "sparse", false, false),
		buildPlanModeReminder(planDir, planFile, true, "sparse", false, false); got != want {
		t.Fatalf("office sparse main text (plan exists) must equal coding sparse: %q vs %q", got, want)
	}
	// Subagent variants render their single parameter.
	if got, want := buildOfficePlanModeReminder(planDir, planFile, false, "sparse", false, true),
		fmt.Sprintf(officeSubagentPlanSparseFormat, planDir); got != want {
		t.Fatalf("office subagent sparse mismatch: %q vs %q", got, want)
	}
	if got, want := buildOfficePlanModeReminder(planDir, planFile, true, "full", true, true),
		fmt.Sprintf(officeSubagentPlanFull, planDir); got != want {
		t.Fatalf("office subagent full mismatch: %q vs %q", got, want)
	}
	// Implementation reminders render marker, plan file, heading in order.
	if got, want := buildOfficePlanImplementationReminder(planFile, "sparse"),
		fmt.Sprintf(officeImplementationSparseFormat, planImplementationReminderMarker, planFile, state.ImplementationHeading); got != want {
		t.Fatalf("office implementation sparse mismatch: %q vs %q", got, want)
	}
	// The full office reminder is the shared execution contract: marker first,
	// then the same text coding conversations receive.
	if got, want := buildOfficePlanImplementationReminder(planFile, "full"),
		planImplementationReminderMarker+" - read carefully.\n\n"+tool.ApprovedPlanExecutionPrompt(planFile); got != want {
		t.Fatalf("office implementation full must be the shared execution contract: %q vs %q", got, want)
	}
}

// Plan mode walls off the project, not the disk (plan 387): every reminder
// family has to say where a write may still land, and none may claim the plan
// directory is the only writable place, or the model plans around a rule the
// runtime no longer keeps.
func TestPlanModeRemindersNameBothWritableRegions(t *testing.T) {
	planDir := filepath.Join("plans", "p", "s")
	planFile := filepath.Join(planDir, "add-s3-sync.md")
	texts := map[string]string{
		"coding full":            buildPlanModeReminder(planDir, planFile, true, "full", false, false),
		"coding sparse":          buildPlanModeReminder(planDir, planFile, true, "sparse", false, false),
		"coding subagent full":   buildPlanModeReminder(planDir, planFile, true, "full", false, true),
		"coding subagent sparse": buildPlanModeReminder(planDir, planFile, true, "sparse", false, true),
		"office full":            buildOfficePlanModeReminder(planDir, planFile, true, "full", false, false),
		"office sparse":          buildOfficePlanModeReminder(planDir, planFile, true, "sparse", false, false),
		"office subagent full":   buildOfficePlanModeReminder(planDir, planFile, true, "full", false, true),
		"office subagent sparse": buildOfficePlanModeReminder(planDir, planFile, true, "sparse", false, true),
	}
	blanket := []string{
		"all other writes blocked",
		"every other write is blocked",
		"no other path is writable",
		"all other paths blocked",
		// The header sentence, which said "any file" while the tool list below
		// it already said OS temp scratch is writable: the reminder contradicted
		// itself, and the model plans around whichever half it read last.
		"create or change any file",
	}
	for name, text := range texts {
		lower := strings.ToLower(text)
		if !strings.Contains(lower, "os temp scratch") {
			t.Fatalf("%s reminder does not name the OS temp scratch region: %q", name, text)
		}
		for _, claim := range blanket {
			if strings.Contains(lower, claim) {
				t.Fatalf("%s reminder still claims the plan directory is the only writable place (%q): %q", name, claim, text)
			}
		}
	}
}

func TestCodingPlanReminderUnchanged(t *testing.T) {
	got := buildPlanModeReminder(filepath.Join("plans", "p", "s"), filepath.Join("plans", "p", "s", "plan.md"), true, "full", false, false)
	if !strings.Contains(got, "Phase 1 - Initial Understanding: explore the codebase") {
		t.Fatalf("coding plan reminder lost its codebase workflow: %q", got)
	}
	// The single-plan branch belongs to the main agent's full reminder only:
	// a sparse reminder or a subagent reminder that repeated it would pay for
	// the same text twice on every request.
	if !strings.Contains(got, agent.SinglePlanModePrompt) {
		t.Fatal("coding full main plan reminder is missing the single-plan workflow")
	}
	// The bug rule is already in the coding system prompt, which plan mode
	// keeps; repeating it here would pay for the same text twice.
	if strings.Contains(got, agent.BugRootCausePrompt) {
		t.Fatal("coding plan reminder repeats the bug rule the system prompt already carries")
	}
	// A decision that belongs to the user is asked for, not taken - including
	// whatever a plan review came back with.
	if !strings.Contains(got, "Do use user_interaction for a decision that is the user's to make") {
		t.Fatal("coding plan mode must send the user's own decisions to the user")
	}
	if !strings.Contains(got, "including every open question a plan review returned") {
		t.Fatal("coding plan mode must say that review open questions reach the user")
	}
	// The plan subagent is the design's independent cold-read critic; only the
	// main agent can dispatch it, so the guidance lives in the full reminder.
	if !strings.Contains(got, "dispatch subagent_send(subagent_type=\"plan\") for an independent cold-read critique") {
		t.Fatal("coding plan reminder must guide the async plan subagent for non-trivial designs")
	}
	if !strings.Contains(got, "- subagent_send with subagent_type=\"plan\": independent read-only critique") {
		t.Fatal("coding plan reminder must name subagent_send for the plan subagent in tool guidance")
	}
	for _, blocking := range []string{"subagent_run subtype=", "subagent_fanout subtype="} {
		if strings.Contains(got, blocking) {
			t.Fatalf("coding plan reminder must not instruct blocking dispatch %q: %q", blocking, got)
		}
	}
	// `process start` runs a command too, and it obeys the same rules (plan 388):
	// a reminder that named only shell would leave the model a second way to
	// start a server or write a file while it believes the project is sealed.
	if !strings.Contains(got, "- process start: the same plan-mode rules as shell") {
		t.Fatal("coding plan reminder must say process start obeys the same rules as shell")
	}
	sparse := buildPlanModeReminder(filepath.Join("plans", "p", "s"), filepath.Join("plans", "p", "s", "plan.md"), true, "sparse", false, false)
	if strings.Contains(sparse, agent.SinglePlanModePrompt) {
		t.Fatal("coding sparse plan reminder must not repeat the single-plan workflow")
	}
	if strings.Contains(sparse, agent.BugRootCausePrompt) {
		t.Fatal("coding sparse plan reminder must not repeat the bug-reproduction rule")
	}
	for _, kind := range []string{"full", "sparse"} {
		sub := buildPlanModeReminder(filepath.Join("plans", "p", "s"), filepath.Join("plans", "p", "s", "plan.md"), true, kind, false, true)
		if strings.Contains(sub, agent.SinglePlanModePrompt) {
			t.Fatalf("coding %s subagent plan reminder must not repeat the single-plan workflow", kind)
		}
		if strings.Contains(sub, "cold-read critique") {
			t.Fatalf("coding %s subagent plan reminder must not guide dispatching a subagent it cannot dispatch", kind)
		}
	}
}

// TestApprovedPlanExecutionReminderIsShared keeps the recurring reminder and
// the immediate exit_plan_mode payload on one contract: coding and office full
// reminders are the marker plus exactly the text the tool hands back, so the
// two surfaces cannot drift apart. The sparse reminders keep their short
// wording, and every reminder still starts with the marker the counter reads.
func TestApprovedPlanExecutionReminderIsShared(t *testing.T) {
	planFile := filepath.Join("plans", "p", "s", "add-s3-sync.md")
	want := planImplementationReminderMarker + " - read carefully.\n\n" + tool.ApprovedPlanExecutionPrompt(planFile)
	for name, got := range map[string]string{
		"coding full": buildPlanImplementationReminder(planFile, "full"),
		"office full": buildOfficePlanImplementationReminder(planFile, "full"),
	} {
		if got != want {
			t.Fatalf("%s reminder is not the shared execution contract:\n got: %q\nwant: %q", name, got, want)
		}
	}
	for name, got := range map[string]string{
		"coding sparse": buildPlanImplementationReminder(planFile, "sparse"),
		"office sparse": buildOfficePlanImplementationReminder(planFile, "sparse"),
	} {
		if !strings.HasPrefix(got, planImplementationReminderMarker) {
			t.Fatalf("%s reminder must start with the counting marker: %q", name, got)
		}
		if strings.Contains(got, "You are the primary executor of an approved plan") {
			t.Fatalf("%s reminder must keep its short wording, not the full contract: %q", name, got)
		}
	}
}

func TestOfficeSubagentPlanReminderSaysNothingAboutCode(t *testing.T) {
	for kind, text := range map[string]string{
		"sparse": buildOfficePlanModeReminder("d", "d/p.md", false, "sparse", false, true),
		"full":   buildOfficePlanModeReminder("d", "d/p.md", false, "full", false, true),
	} {
		lower := strings.ToLower(text)
		// "source references" (ordinary English, part of the verbatim
		// office wording) is not the codegraph references tool: ban the tool
		// name shapes, not the bare word.
		for _, banned := range []string{"codebase", "code_search", ", references", "references:", "definitions", "askuserquestion"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("office subagent %s reminder mentions %q: %q", kind, banned, text)
			}
		}
		if !strings.Contains(lower, "user_interaction") {
			t.Fatalf("office subagent %s reminder must name user_interaction: %q", kind, text)
		}
	}
	full := buildOfficePlanModeReminder("d", "d/p.md", false, "full", false, true)
	if !strings.Contains(full, "NOT available") {
		t.Fatalf("office subagent full reminder must say what is NOT available: %q", full)
	}
}

func TestPlanKeptOnlySuppressesImplementationReminder(t *testing.T) {
	home := t.TempDir()
	sid := "kept-only"

	// With PlanKeptOnly the model must not be nudged into implementing.
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true, PlanKeptOnly: true}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	// state.Set overwrites the whole record, so ownership is recorded after it.
	seedPlanFile(t, home, sid, "001-report.md", "# Plan\n\n- [ ] write the report")
	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeOffice)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("thanks"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if text := allReminderText(inner.gotMsgs); strings.Contains(text, planImplementationReminderMarker) {
		t.Fatalf("kept-only session must not get an implementation reminder: %q", text)
	}

	// Without it the reminder comes back (office wording).
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	seedPlanFile(t, home, sid, "001-report.md", "# Plan\n\n- [ ] write the report")
	inner2 := &capturingLLM{}
	w2 := wrapPlanModeLLMFor(inner2, home, "", state.ProjectTypeOffice)
	if _, err := w2.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	text := allReminderText(inner2.gotMsgs)
	if !strings.Contains(text, planImplementationReminderMarker) {
		t.Fatalf("an approved exit without plan-only must still remind: %q", text)
	}
	if !strings.Contains(text, "You are the primary executor of an approved plan") {
		t.Fatalf("office implementation reminder must carry the shared execution contract: %q", text)
	}
}

// The plan directory does not exist until the first plan file is written, so a
// model that lists it first finds nothing there. Every reminder given before a
// plan file exists says so, so that absence reads as expected rather than as
// the reason a write failed — and so the model does not reach for a shell
// mkdir, which the sandbox refuses inside FOREBRAIN_HOME.
func TestPlanModeReminderSaysWriteFileCreatesThePlanDirectory(t *testing.T) {
	const note = "write_file creates the directory"
	for _, tc := range []struct {
		name       string
		kind       string
		planExists bool
		subagent   bool
		want       bool
	}{
		{name: "full, no plan yet", kind: "full", want: true},
		{name: "sparse, no plan yet", kind: "sparse", want: true},
		{name: "subagent full", kind: "full", subagent: true, want: true},
		{name: "subagent sparse", kind: "sparse", subagent: true, want: true},
		{name: "full, plan exists", kind: "full", planExists: true, want: false},
		{name: "sparse, plan exists", kind: "sparse", planExists: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildPlanModeReminder("/plans/proj/sid", "/plans/proj/sid/p.md", tc.planExists, tc.kind, false, tc.subagent)
			if strings.Contains(got, note) != tc.want {
				t.Fatalf("reminder mentions %q = %v, want %v:\n%s", note, !tc.want, tc.want, got)
			}
		})
	}
}

// test-only readers for a whole configuration document.

// loadDocumentForTest reads a whole configuration document — stored sections
// included — the way appcfg.Load read one before plan 207 narrowed forebrain.yaml
// to its supported keys: parse and normalize, then Load's tail (.env merge,
// ${ENV} expansion, validation). A test that assembles a runtime configuration
// in a file goes through here, because the file itself no longer carries those
// sections.
func loadDocumentForTest(path string) (appcfg.Root, error) {
	root, err := loadPersistedDocumentForTest(path)
	if err != nil {
		return appcfg.Root{}, err
	}
	if err := appcfg.FinishLoad(&root); err != nil {
		return appcfg.Root{}, err
	}
	return root, nil
}

// loadPersistedDocumentForTest is the same read without Load's tail: a ${ENV}
// reference stays a reference, as appcfg.LoadPersisted left it.
func loadPersistedDocumentForTest(path string) (appcfg.Root, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return appcfg.Root{}, err
	}
	return appcfg.ParseRootYAML(body)
}

// peerTreeCtx is one run of one conversation in a directory, the way the
// orchestration loop calls the model: the run id keys what this run was told,
// and the project root is the tree the guards compare against.
func peerTreeCtx(t *testing.T, runID string) context.Context {
	t.Helper()
	ctx := tool.WithProjectRoot(context.Background(), t.TempDir())
	return tool.WithRunID(ctx, runID)
}

// peerReminderMessages is what the wrapper appended to the request the inner
// client saw.
func peerReminderMessages(inner *lspRecordingLLM) []string {
	var out []string
	for _, msg := range inner.gotMsgs {
		if msg.IsMeta {
			out = append(out, llm.TextContent(msg.Parts...))
		}
	}
	return out
}

// peerReminderGolden is the roster the plan's §3.3 template describes, verbatim:
// who is here, what they are on, and what they changed lately.
const peerReminderGolden = "<system-reminder>\n" +
	"Other agents are working in this directory tree right now:\n" +
	"- b (terminal, busy) — task: refactoring the parser; recently edited: b.go, pkg/c.go (+2 more)\n" +
	"Coordinate through peer_send before editing files another agent is working on. " +
	"Do not revert, stash, discard or commit changes you did not make; if a build or test fails " +
	"in files you did not touch, ask the agent working on them instead of fixing it yourself.\n" +
	"</system-reminder>"

func peerWorkTreeListing() []tool.WorkTreePeer {
	return []tool.WorkTreePeer{{
		Name: "b", Kind: "terminal", Status: "busy", Task: "refactoring the parser",
		RecentFiles: []string{"b.go", "pkg/c.go"}, MoreFiles: 2,
	}}
}

// The first request of a run tells the model who else is in this tree, in the
// exact words the plan fixed: this is the one place a model can learn that a
// file it is about to edit belongs to somebody else.
func TestPeerAwarenessReminderOnTheFirstRequestOfARun(t *testing.T) {
	port := &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner := &lspRecordingLLM{}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-first")
	base := []llm.Message{llm.UserMessage(llm.Text("continue"))}
	if _, err := w.Execute(ctx, base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := peerReminderMessages(inner)
	if len(got) != 1 {
		t.Fatalf("reminders = %#v, want exactly one", got)
	}
	if got[0] != peerReminderGolden {
		t.Fatalf("reminder = %q, want %q", got[0], peerReminderGolden)
	}
	// The caller's slice is appended to, never mutated in place.
	if len(base) != 1 {
		t.Fatalf("caller's slice mutated: %d", len(base))
	}
	// And the roster names no vendor: this reminder is forebrain's own.
	for _, banned := range []string{"claude", "anthropic", "openai", "gemini"} {
		if strings.Contains(strings.ToLower(got[0]), banned) {
			t.Fatalf("reminder names %q: %q", banned, got[0])
		}
	}
}

// A second request in the same run, with the tree unchanged, says nothing: the
// model already knows, and every repetition is a message the conversation keeps.
func TestPeerAwarenessReminderIsSilentWhileTheTreeDoesNotChange(t *testing.T) {
	port := &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner := &lspRecordingLLM{}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-stable")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("one"))}, nil); err != nil {
		t.Fatalf("first request: %v", err)
	}
	inner.gotMsgs = nil
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("two"))}, nil); err != nil {
		t.Fatalf("second request: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 0 {
		t.Fatalf("reminders = %#v, want none while the tree is unchanged", got)
	}
	// A different run is told about the same tree: the record is per run.
	inner.gotMsgs = nil
	other := peerTreeCtx(t, "run-peer-other")
	if _, err := w.Execute(other, []llm.Message{llm.UserMessage(llm.Text("three"))}, nil); err != nil {
		t.Fatalf("other run: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 1 {
		t.Fatalf("reminders = %#v, want the other run told once", got)
	}
}

// A tree that changed is reported again, because the new agent is one the model
// has not been told about.
func TestPeerAwarenessReminderRepeatsWhenTheTreeChanges(t *testing.T) {
	port := &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner := &lspRecordingLLM{}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-change")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("one"))}, nil); err != nil {
		t.Fatalf("first request: %v", err)
	}
	// Same roster in another order is not a change: the listing order is not
	// the model's business.
	inner.gotMsgs = nil
	port.workTree = append(peerWorkTreeListing(), tool.WorkTreePeer{Name: "c", Kind: "gateway conversation", Status: "idle"})
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("two"))}, nil); err != nil {
		t.Fatalf("second request: %v", err)
	}
	got := peerReminderMessages(inner)
	if len(got) != 1 {
		t.Fatalf("reminders = %#v, want the changed tree reported", got)
	}
	if !strings.Contains(got[0], "- c (gateway conversation, idle)") {
		t.Fatalf("reminder = %q, want the new agent named", got[0])
	}
	if strings.Contains(got[0], "— task:") && strings.Count(got[0], "- ") != 2 {
		t.Fatalf("reminder = %q, want one line per agent", got[0])
	}
}

// Everybody left: the model was told they were here, so it is told when they
// are not — otherwise it keeps deferring to an agent that is gone.
func TestPeerAwarenessReminderSaysWhenTheOtherAgentsLeave(t *testing.T) {
	port := &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner := &lspRecordingLLM{}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-leave")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("one"))}, nil); err != nil {
		t.Fatalf("first request: %v", err)
	}
	inner.gotMsgs = nil
	port.workTree = nil
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("two"))}, nil); err != nil {
		t.Fatalf("second request: %v", err)
	}
	got := peerReminderMessages(inner)
	want := "<system-reminder>\n" + peerReminderLeftText + "\n</system-reminder>"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("reminders = %#v, want %q", got, want)
	}
	// And once more: the emptiness has been reported, so it stays quiet.
	inner.gotMsgs = nil
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("three"))}, nil); err != nil {
		t.Fatalf("third request: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 0 {
		t.Fatalf("reminders = %#v, want the empty tree reported once", got)
	}
}

// An empty tree on a run's first request says nothing at all: there is no news,
// and a run that never had neighbours does not need to be told it still has
// none.
func TestPeerAwarenessReminderIsSilentWhenTheTreeWasNeverOccupied(t *testing.T) {
	port := &fakePeerDirectory{}
	inner := &lspRecordingLLM{}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	if _, err := w.Execute(peerTreeCtx(t, "run-peer-empty"), []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 0 {
		t.Fatalf("reminders = %#v, want none", got)
	}
}

// A request that failed never reached the model, so the run has not been told
// anything and the next request says it again.
func TestPeerAwarenessReminderIsNotRecordedWhenTheCallFails(t *testing.T) {
	port := &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner := &lspRecordingLLM{err: errors.New("provider down")}
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-fail")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("one"))}, nil); err == nil {
		t.Fatal("inner error must propagate")
	}
	inner.err = nil
	inner.gotMsgs = nil
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("two"))}, nil); err != nil {
		t.Fatalf("second request: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 1 {
		t.Fatalf("reminders = %#v, want the roster offered again after a failed call", got)
	}
}

// No port at all: the wrapper is the identity, so a machine without peer
// coordination pays nothing for a guard it cannot use. And a port installed
// later — the composition root's schedule — is read at call time, not at wrap
// time, which is why the same wrapper starts reporting without being rebuilt.
func TestPeerAwarenessReminderFollowsThePortInstalledLater(t *testing.T) {
	inner := &lspRecordingLLM{}
	var port PeerDirectory
	w := wrapPeerAwarenessReminderLLM(inner, func() PeerDirectory { return port })
	ctx := peerTreeCtx(t, "run-peer-late-port")
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("one"))}, nil); err != nil {
		t.Fatalf("execute without a port: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 0 {
		t.Fatalf("reminders = %#v, want none without a port", got)
	}
	port = &fakePeerDirectory{workTree: peerWorkTreeListing()}
	inner.gotMsgs = nil
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("two"))}, nil); err != nil {
		t.Fatalf("execute with a port: %v", err)
	}
	if got := peerReminderMessages(inner); len(got) != 1 {
		t.Fatalf("reminders = %#v, want the roster once the port exists", got)
	}
}

// A nil port closure leaves the chain untouched: there is nobody to ask and
// nothing to wrap.
func TestPeerAwarenessReminderWithoutAClosureIsTheIdentity(t *testing.T) {
	inner := &lspRecordingLLM{}
	if got := wrapPeerAwarenessReminderLLM(inner, nil); got != inner {
		t.Fatalf("a nil closure must leave the chain unchanged, got %T", got)
	}
}

// captureLLMRequest runs one client against a server that records the request
// it produced and answers with an empty event stream: every client returns from
// that (with an error this ignores), and the request is the point.
type capturedLLMRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

func captureLLMRequest(t *testing.T, cfg *LLMProviderYAML) capturedLLMRequest {
	t.Helper()
	var (
		mu  sync.Mutex
		got capturedLLMRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = capturedLLMRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body)}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	cfg.BaseURL = strings.ReplaceAll(cfg.BaseURL, "SRV", srv.URL)
	client, err := NewLLMFromYAML(cfg)
	if err != nil {
		t.Fatalf("NewLLMFromYAML(%s/%s) error = %v", cfg.Provider, cfg.Model, err)
	}
	if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err == nil {
		t.Logf("Execute(%s/%s) returned no error against an empty stream", cfg.Provider, cfg.Model)
	}
	mu.Lock()
	defer mu.Unlock()
	return got
}

// TestNewLLMFromYAMLCustomModelSpeaksTheProtocolItNames pins the custom-model
// rule: the provider id is a placeholder, so the api_path is what decides the
// protocol — and the model name travels verbatim, vendor prefix and all.
func TestNewLLMFromYAMLCustomModelSpeaksTheProtocolItNames(t *testing.T) {
	t.Setenv("CUSTOM_API_KEY", "")
	for _, tc := range []struct {
		name    string
		apiPath string
		want    string
	}{
		{name: "chat completions", apiPath: appcfg.APIPathChatCompletions, want: "/chat/completions"},
		{name: "responses", apiPath: appcfg.APIPathResponses, want: "/responses"},
		{name: "anthropic messages", apiPath: appcfg.APIPathAnthropicMessages, want: "/v1/messages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := captureLLMRequest(t, &LLMProviderYAML{
				Provider: appcfg.CustomProvider,
				Model:    "openai/gpt-4o",
				APIKey:   "sk-custom",
				BaseURL:  "SRV",
				APIPath:  tc.apiPath,
			})
			if got.Path != tc.want {
				t.Fatalf("request path = %q, want %q", got.Path, tc.want)
			}
			if !strings.Contains(got.Body, `"openai/gpt-4o"`) {
				t.Fatalf("request body does not carry the model verbatim: %s", got.Body)
			}
		})
	}
}

// TestNewLLMFromYAMLCustomModelNeedsAProtocol pins the required protocol: a
// custom model cannot infer one from a catalog that does not know it.
func TestNewLLMFromYAMLCustomModelNeedsAProtocol(t *testing.T) {
	_, err := NewLLMFromYAML(&LLMProviderYAML{
		Provider: appcfg.CustomProvider,
		Model:    "my-model",
		APIKey:   "sk-custom",
		BaseURL:  "https://example.test/v1",
	})
	if err == nil || !strings.Contains(err.Error(), "a custom model needs an API protocol") {
		t.Fatalf("error = %v, want the missing-protocol sentence", err)
	}
}

// TestNewLLMFromYAMLMinimaxBaseURLWithoutTrailingSlash pins the normalized
// endpoint: the registry stores no trailing slash, and the Messages client
// still reaches /v1/messages under it.
func TestNewLLMFromYAMLMinimaxBaseURLWithoutTrailingSlash(t *testing.T) {
	got := captureLLMRequest(t, &LLMProviderYAML{
		Provider: "minimax",
		Model:    "minimax-m2",
		APIKey:   "sk-minimax",
		BaseURL:  "SRV/anthropic",
	})
	if got.Path != "/anthropic/v1/messages" {
		t.Fatalf("request path = %q, want /anthropic/v1/messages", got.Path)
	}
}

// TestNewLLMFromYAMLMaxOutputTokens pins the row's own output limit: it is the
// exact value the request carries, above any catalog default.
func TestNewLLMFromYAMLMaxOutputTokens(t *testing.T) {
	got := captureLLMRequest(t, &LLMProviderYAML{
		Provider:        appcfg.CustomProvider,
		Model:           "my-model",
		APIKey:          "sk-custom",
		BaseURL:         "SRV",
		APIPath:         appcfg.APIPathChatCompletions,
		MaxOutputTokens: 1234,
	})
	var body struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("request body is not JSON: %v (%s)", err, got.Body)
	}
	if body.MaxTokens != 1234 {
		t.Fatalf("max_tokens = %d, want the row's 1234", body.MaxTokens)
	}
}

// TestNewLLMFromYAMLCapsRowOutputAtCatalogLimit follows a stored row from its
// projection all the way into the Chat Completions request body: an over-limit
// row cap reaches the wire capped at the catalog maximum, while an unknown
// model keeps its row budget.
func TestNewLLMFromYAMLCapsRowOutputAtCatalogLimit(t *testing.T) {
	t.Run("glm-5.4 over-limit row sends catalog maximum", func(t *testing.T) {
		configured := int64(256000)
		projected := appcfg.ProviderFromModelRow(appcfg.LLMModelConfig{
			ID: "glm54-over-limit", Provider: "zhipuai", Model: "glm-5.4",
			BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4", APIPath: appcfg.APIPathChatCompletions,
			APIKey: "sk-local-test",
			Caps:   appcfg.LLMModelCaps{MaxOutput: &configured},
		})
		cfg := llmYAMLsFromResolved([]appcfg.AgentLLMProviderConfig{projected})[0]
		cfg.BaseURL = "SRV"
		got := captureLLMRequest(t, cfg)
		var body struct {
			Model     string `json:"model"`
			MaxTokens int64  `json:"max_tokens"`
		}
		if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
			t.Fatalf("request body is not JSON: %v (%s)", err, got.Body)
		}
		if body.Model != "glm-5.4" {
			t.Fatalf("request model = %q, want glm-5.4", body.Model)
		}
		if body.MaxTokens != 131072 {
			t.Fatalf("max_tokens = %d, want catalog ceiling 131072 (body %s)", body.MaxTokens, got.Body)
		}
	})

	t.Run("unknown custom model keeps its row budget", func(t *testing.T) {
		configured := int64(1234)
		projected := appcfg.ProviderFromModelRow(appcfg.LLMModelConfig{
			ID: "unknown-custom", Provider: appcfg.CustomProvider, Model: "my-model",
			BaseURL: "https://example.invalid/v1", APIPath: appcfg.APIPathChatCompletions,
			APIKey: "sk-local-test",
			Caps:   appcfg.LLMModelCaps{MaxOutput: &configured},
		})
		cfg := llmYAMLsFromResolved([]appcfg.AgentLLMProviderConfig{projected})[0]
		cfg.BaseURL = "SRV"
		got := captureLLMRequest(t, cfg)
		var body struct {
			MaxTokens int64 `json:"max_tokens"`
		}
		if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
			t.Fatalf("request body is not JSON: %v (%s)", err, got.Body)
		}
		if body.MaxTokens != 1234 {
			t.Fatalf("max_tokens = %d, want unknown custom row's 1234", body.MaxTokens)
		}
	})
}

// TestNewLLMFromYAMLVerbatimSendsToTheExactURL pins 「自定义协议」: the base URL
// is the complete request URL, nothing is appended to it, and the body is Chat
// Completions shape.
func TestNewLLMFromYAMLVerbatimSendsToTheExactURL(t *testing.T) {
	got := captureLLMRequest(t, &LLMProviderYAML{
		Provider:    appcfg.CustomProvider,
		Model:       "my/model",
		APIKey:      "sk-custom",
		BaseURL:     "SRV/llm/v2/chat",
		APIPath:     appcfg.APIPathChatCompletions,
		URLVerbatim: true,
	})
	if got.Method != http.MethodPost {
		t.Fatalf("method = %q, want POST", got.Method)
	}
	if got.Path != "/llm/v2/chat" {
		t.Fatalf("request path = %q, want the exact /llm/v2/chat", got.Path)
	}
	if !strings.Contains(got.Body, `"messages"`) || !strings.Contains(got.Body, `"my/model"`) {
		t.Fatalf("request body is not a Chat Completions request: %s", got.Body)
	}

	// The same row without the flag appends the protocol's path.
	appended := captureLLMRequest(t, &LLMProviderYAML{
		Provider: appcfg.CustomProvider,
		Model:    "my/model",
		APIKey:   "sk-custom",
		BaseURL:  "SRV/v2",
		APIPath:  appcfg.APIPathChatCompletions,
	})
	if appended.Path != "/v2/chat/completions" {
		t.Fatalf("request path = %q, want /v2/chat/completions", appended.Path)
	}
}

// TestNewLLMFromYAMLVerbatimRefusesAnythingButACustomChatModel pins the guard:
// the custom protocol belongs to a custom model speaking Chat Completions.
func TestNewLLMFromYAMLVerbatimRefusesAnythingButACustomChatModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  *LLMProviderYAML
	}{
		{name: "another provider", cfg: &LLMProviderYAML{
			Provider: "openai", Model: "gpt-5", APIKey: "k", BaseURL: "https://example.test/v1",
			APIPath: appcfg.APIPathChatCompletions, URLVerbatim: true,
		}},
		{name: "another protocol", cfg: &LLMProviderYAML{
			Provider: appcfg.CustomProvider, Model: "my-model", APIKey: "k", BaseURL: "https://example.test/v1",
			APIPath: appcfg.APIPathAnthropicMessages, URLVerbatim: true,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewLLMFromYAML(tc.cfg)
			if err == nil || !strings.Contains(err.Error(), "custom protocol is only for custom models") {
				t.Fatalf("error = %v, want the custom-protocol guard", err)
			}
		})
	}
}

// TestNewLLMFromYAMLVolcengineCodingPlanSpeaksMessages pins the registry row
// owner added: an Anthropic-protocol Coding Plan client posts to
// /api/coding/v1/messages.
func TestNewLLMFromYAMLVolcengineCodingPlanSpeaksMessages(t *testing.T) {
	llm.SetBuiltinModels("volcengine", []llm.Model{{ID: "doubao-seed-evolving", ContextWindow: 1024000, DefaultMaxTokens: 256000}})
	t.Cleanup(func() { llm.SetBuiltinModels("volcengine", nil) })
	got := captureLLMRequest(t, &LLMProviderYAML{
		Provider: "volcengine",
		Model:    "doubao-seed-evolving",
		APIKey:   "ark-key",
		BaseURL:  "SRV/api/coding",
		APIPath:  appcfg.APIPathAnthropicMessages,
	})
	if got.Path != "/api/coding/v1/messages" {
		t.Fatalf("request path = %q, want /api/coding/v1/messages", got.Path)
	}
}

// A handed-off plan reminds with the tech-lead contract — the marker it
// shares keeps the accounting, the words tell the primary agent to dispatch
// one executor subagent on the chosen row instead of implementing. Without a
// hand-off the reminder is the self-execution one, verbatim as before.
func TestPlanHandOffReminderIsTheTechLeadContract(t *testing.T) {
	home := t.TempDir()
	sid := "hand-off-remind"
	handOff := state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3"}
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true, PlanHandOff: &handOff}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	// state.Set overwrites the whole record, so ownership is recorded after it.
	seedPlanFile(t, home, sid, "001-report.md", "# Plan\n\n- [ ] write the report")

	inner := &capturingLLM{}
	w := wrapPlanModeLLMFor(inner, home, "", state.ProjectTypeCoding)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	text := allReminderText(inner.gotMsgs)
	if !strings.Contains(text, planImplementationReminderMarker) {
		t.Fatalf("a handed-off plan must still remind: %q", text)
	}
	if !strings.Contains(text, "You are the tech lead for an approved plan") {
		t.Fatalf("the reminder must carry the tech-lead contract: %q", text)
	}
	if !strings.Contains(text, `model "`+"llm_row2"+`"`) {
		t.Fatalf("the contract must dispatch on the recorded row id: %q", text)
	}
	if strings.Contains(text, "You are the primary executor of an approved plan") {
		t.Fatalf("a handed-off plan must not run the self-execution contract: %q", text)
	}

	// The level the approval named rides the same contract as an argument.
	withLevel := buildPlanHandOffReminder("/plans/p/plan.md", state.PlanHandOff{
		ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", Effort: "xhigh",
	}, "full")
	if !strings.Contains(withLevel, `model "llm_row2", reasoning_effort "xhigh"`) {
		t.Fatalf("the reminder must name both approval choices as arguments: %q", withLevel)
	}

	// The sparse form keeps the same core: review the worktree, record the
	// verdict — with the shared marker and heading.
	sparse := buildPlanHandOffReminder("/plans/p/plan.md", handOff, "sparse")
	if !strings.Contains(sparse, planImplementationReminderMarker) ||
		!strings.Contains(sparse, state.ImplementationHeading) ||
		!strings.Contains(sparse, "review the executor's worktree yourself") {
		t.Fatalf("sparse hand-off reminder = %q", sparse)
	}

	// Without a hand-off the ordinary reminder is unchanged, office included.
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	seedPlanFile(t, home, sid, "001-report.md", "# Plan\n\n- [ ] write the report")
	inner2 := &capturingLLM{}
	w2 := wrapPlanModeLLMFor(inner2, home, "", state.ProjectTypeOffice)
	if _, err := w2.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if text := allReminderText(inner2.gotMsgs); !strings.Contains(text, "You are the primary executor of an approved plan") {
		t.Fatalf("ordinary exit keeps the self-execution contract: %q", text)
	}

	// PlanKeptOnly still suppresses everything, hand-off or not.
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true, PlanKeptOnly: true, PlanHandOff: &handOff}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	inner3 := &capturingLLM{}
	w3 := wrapPlanModeLLMFor(inner3, home, "", state.ProjectTypeCoding)
	if _, err := w3.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if text := allReminderText(inner3.gotMsgs); strings.Contains(text, planImplementationReminderMarker) {
		t.Fatalf("kept-only session must not get an implementation reminder: %q", text)
	}

	// A hand-off recorded as in place (plan 439) reminds with the in-place
	// contract: the executor's changes are reviewed in the project directory,
	// never in a worktree. A fresh capture, so the worktree reminder from the
	// start of this test stays out of the assertion.
	inPlace := state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", InPlace: true}
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true, PlanHandOff: &inPlace}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	seedPlanFile(t, home, sid, "001-report.md", "# Plan\n\n- [ ] write the report")
	inner4 := &capturingLLM{}
	w4 := wrapPlanModeLLMFor(inner4, home, "", state.ProjectTypeCoding)
	if _, err := w4.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if text := allReminderText(inner4.gotMsgs); !strings.Contains(text, "You are the tech lead for an approved plan") || !strings.Contains(text, "directly in the project directory") {
		t.Fatalf("an in-place hand-off must remind with the in-place contract: %q", text)
	}
	for _, gone := range []string{".worktrees", "review the executor's worktree"} {
		if text := allReminderText(inner4.gotMsgs); strings.Contains(text, gone) {
			t.Fatalf("an in-place hand-off reminder must not say %q: %q", gone, text)
		}
	}

	// Its sparse form says the same.
	sparseInPlace := buildPlanHandOffReminder("/plans/p/plan.md", inPlace, "sparse")
	for _, want := range []string{planImplementationReminderMarker, state.ImplementationHeading, "review the executor's changes in the project directory yourself"} {
		if !strings.Contains(sparseInPlace, want) {
			t.Fatalf("sparse in-place hand-off reminder = %q, want %q", sparseInPlace, want)
		}
	}
}

// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model the entry names — `model: [a, b]` expanding
// the way a provider list used to — with the row ids llm-1, llm-2, … in order.
// A definition then names one of them with default_model, and a built-in
// subagent type with agents.subagent_models.<type>.model.
// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model the entry names — `model: [a, b]` expanding
// the way a provider list used to — with the row ids llm-1, llm-2, … in order.
// A definition then names one of them with default_model, and a built-in
// subagent type with agents.subagent_models.<type>.model.
func modelRowsForTest(entries ...appcfg.AgentLLMProviderConfig) []appcfg.LLMModelConfig {
	var rows []appcfg.LLMModelConfig
	for _, entry := range entries {
		models := append(appcfg.StringList(nil), entry.Models...)
		if len(models) == 0 && entry.Model != "" {
			models = appcfg.StringList{entry.Model}
		}
		if len(models) == 0 {
			models = appcfg.StringList{""}
		}
		for _, model := range models {
			rows = append(rows, appcfg.LLMModelConfig{
				ID:          fmt.Sprintf("llm-%d", len(rows)+1),
				Provider:    entry.Provider,
				Model:       model,
				BaseURL:     entry.BaseURL,
				APIPath:     entry.APIPath,
				APIKey:      entry.APIKey,
				Params:      append(appcfg.LLMRequestParams(nil), entry.Params...),
				URLVerbatim: entry.URLVerbatim,
			})
		}
	}
	return rows
}

// TestNewLLMFromYAMLRunsProviderTheBuildDoesNotKnow pins the run-side half of
// the "configure it and it runs" invariant (owner 2026-11-19): a complete row
// whose provider this build knows nothing about builds a client and dials, the
// api_path alone choosing the protocol. The request reaching the endpoint —
// not merely the client constructing — is the point.
func TestNewLLMFromYAMLRunsProviderTheBuildDoesNotKnow(t *testing.T) {
	for _, k := range []string{
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY",
	} {
		t.Setenv(k, "")
	}

	t.Run("an unknown provider dials chat completions with its key", func(t *testing.T) {
		srv, calls := openCodeGateway(t)
		runOpenCodeClient(t, &LLMProviderYAML{
			Provider: "novendor-xyz", Model: "fake-1", APIKey: "sk-novendor",
			BaseURL: srv.URL + "/v1", APIPath: "/chat/completions",
		})
		got := calls()
		if len(got) == 0 {
			t.Fatal("no request reached the endpoint")
		}
		if !strings.Contains(got[0].Path, "/chat/completions") {
			t.Fatalf("request path = %q, want it naming /chat/completions", got[0].Path)
		}
		if got[0].Auth != "Bearer sk-novendor" {
			t.Fatalf("Authorization = %q, want the row's key", got[0].Auth)
		}
	})

	t.Run("an unknown provider dials messages when the path names them", func(t *testing.T) {
		srv, calls := openCodeGateway(t)
		runOpenCodeClient(t, &LLMProviderYAML{
			Provider: "novendor-xyz", Model: "fake-1", APIKey: "sk-novendor",
			BaseURL: srv.URL, APIPath: "/v1/messages",
		})
		got := calls()
		if len(got) == 0 {
			t.Fatal("no request reached the endpoint")
		}
		if !strings.Contains(got[0].Path, "/v1/messages") {
			t.Fatalf("request path = %q, want it naming /v1/messages", got[0].Path)
		}
	})
}

// -------- Plan sets: reminders, the loop, and the office wording ---------

// ownedPlanSet seeds a two-phase plan set the conversation owns and returns it
// as the store resolves it, so a test compares against what production resolves
// rather than rebuilding it.
func ownedPlanSet(t *testing.T, home, sid string) state.PlanSet {
	t.Helper()
	if err := writeOwnedPlanFile(home, sid, "001-foundation.md", "# 001 Foundation\n\n- [ ] build the storage layer\n"); err != nil {
		t.Fatalf("seed 001: %v", err)
	}
	if err := writeOwnedPlanFile(home, sid, "002-rollout.md", "# 002 Rollout\n\n- [ ] ship it\n"); err != nil {
		t.Fatalf("seed 002: %v", err)
	}
	return state.PlanSetForSession("", home, sid)
}

// T24: the full plan-mode reminder carries the plans/-directory section for the
// main agent in both project types, and never for a subagent — a worker cannot
// act on the set, so the text would be paid for and wasted.
func TestPlanModeSetSectionRidesTheFullReminderOnly(t *testing.T) {
	home := t.TempDir()
	sid := "set-section"
	setMode(t, home, sid, state.ModePlan, 0)
	seedPlanFile(t, home, sid, "001-foundation.md", "# 001\n")

	for _, tc := range []struct {
		name     string
		office   bool
		subagent bool
		want     bool
	}{
		{name: "coding main agent", want: true},
		{name: "office main agent", office: true, want: true},
		{name: "coding subagent", subagent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &capturingLLM{}
			projectType := state.ProjectTypeCoding
			if tc.office {
				projectType = state.ProjectTypeOffice
			}
			w := wrapPlanModeLLMFor(inner, home, "", projectType)
			ctx := llm.WithAgentSessionID(context.Background(), sid)
			if tc.subagent {
				ctx = tool.WithSubagentType(ctx, "general-purpose")
			}
			if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("design"))}, nil); err != nil {
				t.Fatalf("execute: %v", err)
			}
			text := lastReminderBody(inner.gotMsgs)
			has := strings.Contains(text, "## Plans live in the project's plans/ directory")
			if has != tc.want {
				t.Fatalf("set section present=%v want %v: %q", has, tc.want, text)
			}
			if tc.want && !strings.Contains(text, "Only README.md links to the plan files") {
				t.Fatalf("set section lost the index rule: %q", text)
			}
		})
	}
}

// T25: a sparse reminder adds one line about the set — and exactly one, and only
// while the episode is a set.
func TestPlanSetSparseNoteFollowsOwnership(t *testing.T) {
	single := state.PlanSetForSession("", t.TempDir(), "nobody")
	if got := appendPlanSetGuidance("base", "sparse", false, single); got != "base" {
		t.Fatalf("a single plan gained a set note: %q", got)
	}
	set := state.PlanSet{Entry: state.PlanFile{Path: "/p/plans/README.md"}, Phases: []state.PlanFile{{Path: "/p/plans/001.md"}, {Path: "/p/plans/002.md"}}}
	got := appendPlanSetGuidance("base", "sparse", false, set)
	want := "base Plan set active: 2 files you authored in plans/, execution order by NNN - approval covers your whole set."
	if got != want {
		t.Fatalf("sparse set note:\n got: %q\nwant: %q", got, want)
	}
	// A subagent gets neither the section nor the note.
	if got := appendPlanSetGuidance("base", "sparse", true, set); got != "base" {
		t.Fatalf("a subagent gained the set note: %q", got)
	}
}

// T26: the follow-through loop names the first phase that has not recorded its
// implementation, and counts what has.
func TestPlanSetFollowThroughNamesTheNextPhase(t *testing.T) {
	home := t.TempDir()
	sid := "set-progress"
	set := ownedPlanSet(t, home, sid)

	next, done := firstUnfinishedPlanPhase(set)
	if done != 0 || next != set.Phases[0].Path {
		t.Fatalf("first unfinished phase=%q done=%d want %q/0", next, done, set.Phases[0].Path)
	}
	// Mark the first phase done: the loop moves on to the second.
	recorded := "# 001 Foundation\n\n- [x] build the storage layer\n\n" + state.ImplementationHeading + "\n\nLanded.\n"
	if err := os.WriteFile(set.Phases[0].Path, []byte(recorded), 0o600); err != nil {
		t.Fatalf("record phase 1: %v", err)
	}
	set = state.PlanSetForSession("", home, sid)
	next, done = firstUnfinishedPlanPhase(set)
	if done != 1 || next != set.Phases[1].Path {
		t.Fatalf("second iteration: next=%q done=%d want %q/1", next, done, set.Phases[1].Path)
	}

	sparse := buildPlanSetImplementationReminder(set, done, len(set.Phases), next, "sparse", false)
	want := planImplementationReminderMarker + ". Plan set: 1 of 2 phases carry their implementation record. Next phase: " + next + ". Append the implementation record to it when its work is done."
	if sparse != want {
		t.Fatalf("sparse set reminder:\n got: %q\nwant: %q", sparse, want)
	}
	full := buildPlanSetImplementationReminder(set, done, len(set.Phases), next, "full", false)
	if !strings.HasPrefix(full, planImplementationReminderMarker) {
		t.Fatalf("full set reminder must carry the marker: %q", full)
	}
	if want := planImplementationReminderMarker + "\n\n" + tool.ApprovedPlanSetExecutionPrompt(set.EntryPath(), set.PhasePaths()); full != want {
		t.Fatalf("full set reminder is not the set contract:\n got: %q\nwant: %q", full, want)
	}
}

// T27: once every phase carries its record the loop closes and no reminder is
// injected at all.
func TestPlanSetFollowThroughStopsWhenEveryPhaseIsRecorded(t *testing.T) {
	home := t.TempDir()
	sid := "set-closed"
	exitedPlanState(t, home, sid)
	ownedPlanSet(t, home, sid)
	set := state.PlanSetForSession("", home, sid)
	for _, phase := range set.Phases {
		body := "# " + phase.Name + "\n\n- [x] done\n\n" + state.ImplementationHeading + "\n\nLanded.\n"
		if err := os.WriteFile(phase.Path, []byte(body), 0o600); err != nil {
			t.Fatalf("record %s: %v", phase.Name, err)
		}
	}

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("status?"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if text := allReminderText(inner.gotMsgs); strings.Contains(text, planImplementationReminderMarker) {
		t.Fatalf("a fully recorded set must not remind: %q", text)
	}
}

// T28: a handed-off set reminds with the per-phase tech-lead contract, and its
// sparse form names the phase whose executor is next.
func TestPlanSetHandOffReminderIsTheSetContract(t *testing.T) {
	home := t.TempDir()
	sid := "set-hand-off"
	handOff := state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", Effort: "xhigh"}
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent, HasExitedPlan: true, PlanHandOff: &handOff}); err != nil {
		t.Fatalf("state.Set: %v", err)
	}
	set := ownedPlanSet(t, home, sid)

	inner := &capturingLLM{}
	w := wrapPlanModeLLM(inner, home)
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := w.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("go"))}, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	text := allReminderText(inner.gotMsgs)
	want := planImplementationReminderMarker + "\n\n" + tool.HandOffPlanSetExecutionPrompt(set.EntryPath(), set.PhasePaths(), "zhipuai/glm-5.3", "llm_row2", "xhigh", false)
	if !strings.Contains(text, want) {
		t.Fatalf("handed-off set reminder is not the set contract:\n got: %q\nwant: %q", text, want)
	}
	if strings.Contains(text, "You are the primary executor") {
		t.Fatalf("a handed-off set must not run the self-execution contract: %q", text)
	}

	next, done := firstUnfinishedPlanPhase(set)
	sparse := buildPlanSetHandOffReminder(set, handOff, done, len(set.Phases), next, "sparse")
	wantSparse := planImplementationReminderMarker + ". Plan set handed to zhipuai/glm-5.3: 0 of 2 phases carry their implementation record. Next phase: " + next + ". Dispatch its executor, review, and record the verdict."
	if sparse != wantSparse {
		t.Fatalf("sparse set hand-off reminder:\n got: %q\nwant: %q", sparse, wantSparse)
	}
}

// T28 for a set handed off in place (plan 439): the full reminder is the
// in-place set contract, and the sparse form — which never named a worktree —
// reads the same as before.
func TestPlanSetHandOffReminderInPlaceIsTheInPlaceSetContract(t *testing.T) {
	set := state.PlanSet{
		Entry:  state.PlanFile{Path: "/p/plans/README.md"},
		Phases: []state.PlanFile{{Path: "/p/plans/001.md"}, {Path: "/p/plans/002.md"}},
	}
	h := state.PlanHandOff{ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", Effort: "xhigh", InPlace: true}
	got := buildPlanSetHandOffReminder(set, h, 0, len(set.Phases), "", "full")
	want := planImplementationReminderMarker + "\n\n" + tool.HandOffPlanSetExecutionPrompt(set.EntryPath(), set.PhasePaths(), "zhipuai/glm-5.3", "llm_row2", "xhigh", true)
	if got != want {
		t.Fatalf("in-place set hand-off reminder:\n got: %q\nwant: %q", got, want)
	}
	if strings.Contains(got, ".worktrees") {
		t.Fatalf("an in-place set reminder must not name a worktree directory: %q", got)
	}
	if sparse := buildPlanSetHandOffReminder(set, h, 0, 2, "", "sparse"); strings.Contains(sparse, "worktree") {
		t.Fatalf("the sparse set hand-off reminder never named a worktree: %q", sparse)
	}
}

// T29: office gets the same set follow-through in its own wording, and the four
// frozen office format constants are untouched by it.
func TestPlanSetOfficeFollowThroughUsesItsOwnWording(t *testing.T) {
	set := state.PlanSet{
		Entry:  state.PlanFile{Path: "/p/plans/README.md"},
		Phases: []state.PlanFile{{Path: "/p/plans/001.md"}, {Path: "/p/plans/002.md"}},
	}
	got := buildPlanSetImplementationReminder(set, 0, 2, "/p/plans/001.md", "sparse", true)
	want := planImplementationReminderMarker + ". Plan set: 0 of 2 phases carry their implementation record. Next phase: /p/plans/001.md. Append the implementation record to it when its work is done."
	if got != want {
		t.Fatalf("office sparse set reminder:\n got: %q\nwant: %q", got, want)
	}
	// The office constants the golden file pins are still the four frozen ones:
	// the set wording lives in its own name, not in them.
	for _, frozen := range []string{officeMainPlanFullFormat, officeSubagentPlanFull, officeSubagentPlanSparseFormat, officeImplementationSparseFormat} {
		if strings.Contains(frozen, "phases carry their implementation record") {
			t.Fatalf("a frozen office format constant was rewritten to carry the set wording: %q", frozen)
		}
	}
}

// The checklist reminder (plan 400): a session_todo list is a single-episode
// contract with no engine-side follow-through, so a long session that finished
// a list and then received new work kept the finished list frozen for the rest
// of the run. These tests pin the reminder that closes that gap — when it
// fires, when it must stay silent, and the cadence that keeps it from
// accumulating one copy per turn.

func todoReminderCtx(t *testing.T, sid, runID string) (context.Context, *reminderAdoptionSink) {
	t.Helper()
	sink := &reminderAdoptionSink{}
	ctx := withReminderAdoptionSink(llm.WithAgentSessionID(context.Background(), sid), sink)
	return tool.WithRunID(ctx, runID), sink
}

func closedTodoList(t *testing.T, stateRoot, sid string) {
	t.Helper()
	if _, err := state.Replace(stateRoot, sid, []state.Item{
		{ID: "1", Content: "round one step", Status: state.StatusCompleted},
	}); err != nil {
		t.Fatalf("seed list: %v", err)
	}
}

func openTodoList(t *testing.T, stateRoot, sid string) {
	t.Helper()
	if _, err := state.Replace(stateRoot, sid, []state.Item{
		{ID: "1", Content: "old step", Status: state.StatusInProgress},
	}); err != nil {
		t.Fatalf("seed list: %v", err)
	}
}

func todoWriteMsg(id, args string) llm.Message {
	return llm.AssistantMessage(nil, llm.ToolCall{
		ID:       id,
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "session_todo", Arguments: args},
	})
}

func msgsAfterClosedList(task string) []llm.Message {
	return []llm.Message{
		todoWriteMsg("c1", `{"action":"set","items":[{"id":"1","content":"round one step","status":"completed"}]}`),
		llm.ToolResultMessage("c1", llm.Text(`{"items":[{"id":"1","status":"completed"}]}`)),
		llm.UserMessage(llm.Text(task)),
	}
}

// followReminderMsg is one adopted follow-through reminder, as the transcript
// reads it back.
func followReminderMsg() llm.Message {
	return planReminderMessage(sessionTodoFollowThroughText)
}

// todoTasks is n plain human turns, the shape of a session that keeps working
// without touching its checklist.
func todoTasks(n int) []llm.Message {
	out := make([]llm.Message, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, llm.UserMessage(llm.Text(fmt.Sprintf("task %d: keep going", i+1))))
	}
	return out
}

// runTodoReminder executes the wrapper over base the way the run chain does and
// returns what the inner client received.
func runTodoReminder(t *testing.T, ctx context.Context, stateRoot string, base []llm.Message) []llm.Message {
	t.Helper()
	inner := &lspRecordingLLM{}
	w := wrapSessionTodoReminderLLM(inner, stateRoot)
	if _, err := w.Execute(ctx, base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return inner.gotMsgs
}

// todoReminderSent unwraps the single reminder the wrapper appended, failing
// the test when the request was left untouched or carried more than one.
func todoReminderSent(t *testing.T, base, got []llm.Message) string {
	t.Helper()
	if len(got) != len(base)+1 {
		t.Fatalf("inner got %d messages, want %d (request plus one reminder)", len(got), len(base)+1)
	}
	for i := range base {
		if got[i].Role != base[i].Role || got[i].IsMeta != base[i].IsMeta {
			t.Fatalf("message %d rewritten: %+v -> %+v", i, base[i], got[i])
		}
	}
	last := got[len(got)-1]
	if last.Role != llm.RoleUser || !last.IsMeta {
		t.Fatalf("reminder must be an IsMeta user message, got %+v", last)
	}
	text := llm.TextContent(last.Parts...)
	const open, close = "<system-reminder>\n", "\n</system-reminder>"
	if !strings.HasPrefix(text, open) || !strings.HasSuffix(text, close) {
		t.Fatalf("reminder is not wrapped as a system-reminder message: %q", text)
	}
	return strings.TrimSuffix(strings.TrimPrefix(text, open), close)
}

func todoReminderAbsent(t *testing.T, base, got []llm.Message) {
	t.Helper()
	if len(got) != len(base) {
		t.Fatalf("inner got %d messages, want %d (no reminder)", len(got), len(base))
	}
}

func TestSessionTodoReminderFiresWhenNewWorkArrivesAfterClosedList(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-closed-new-work"
	closedTodoList(t, stateRoot, sid)
	ctx, sink := todoReminderCtx(t, sid, "run-1")
	base := msgsAfterClosedList("task two")
	got := runTodoReminder(t, ctx, stateRoot, base)

	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q\nwant %q", text, sessionTodoFollowThroughText)
	}
	// The caller's request is appended to, never mutated in place.
	if len(base) != 3 {
		t.Fatalf("caller's slice mutated: %d messages", len(base))
	}
	adopted := sink.take()
	if len(adopted) != 1 || adopted[0].insertAt != len(base) {
		t.Fatalf("adoptions=%+v want one at the end of the request", adopted)
	}
	// The reminder is the engine's, in the project's own words: a
	// provider-flavoured instruction would not survive a model switch.
	for _, foreign := range []string{"claude", "anthropic", "openai", "gemini"} {
		if strings.Contains(strings.ToLower(sessionTodoFollowThroughText), foreign) {
			t.Fatalf("reminder text names %q", foreign)
		}
	}
}

func TestSessionTodoReminderSilentWhileTheClosingRunFinishes(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-closing-run"
	closedTodoList(t, stateRoot, sid)
	ctx, sink := todoReminderCtx(t, sid, "run-2")
	// The run that closes the list keeps iterating on tool results alone.
	base := msgsAfterClosedList("")
	base = base[:2]
	got := runTodoReminder(t, ctx, stateRoot, base)

	todoReminderAbsent(t, base, got)
	if adopted := sink.take(); len(adopted) != 0 {
		t.Fatalf("adoptions=%+v want none", adopted)
	}
}

func TestSessionTodoReminderSilentWhileTheListIsFreshlyOpen(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-open-fresh"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-3")
	base := append(msgsAfterClosedList(""), llm.UserMessage(llm.Text("carry on")))
	got := runTodoReminder(t, ctx, stateRoot, base)

	todoReminderAbsent(t, base, got)
}

func TestSessionTodoReminderSilentWhenNoListExists(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-no-list"
	ctx, _ := todoReminderCtx(t, sid, "run-4")
	base := []llm.Message{llm.UserMessage(llm.Text("do the whole task"))}
	got := runTodoReminder(t, ctx, stateRoot, base)

	todoReminderAbsent(t, base, got)
}

func TestSessionTodoReminderOncePerClosedEpisode(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-closed-episode"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-5")
	base := msgsAfterClosedList("task two")
	got := runTodoReminder(t, ctx, stateRoot, base)
	todoReminderSent(t, base, got)

	// The model ignored it and kept working: the reminder is already in the
	// transcript, so the next turns carry nothing (the failing sessions of the
	// bug report ignored a single instruction across 61 tool results, and plan
	// 400's first design then stacked one reminder per turn).
	withReminder := append(base, followReminderMsg())
	got = runTodoReminder(t, ctx, stateRoot, withReminder)
	todoReminderAbsent(t, withReminder, got)

	later := append(withReminder, llm.UserMessage(llm.Text("task three: another follow-up")))
	got = runTodoReminder(t, ctx, stateRoot, later)
	todoReminderAbsent(t, later, got)

	// A new checklist write starts a new episode: the old reminder now sits
	// before the boundary and does not suppress the fresh nudge.
	closedTodoList(t, stateRoot, sid)
	next := append(later,
		todoWriteMsg("c2", `{"action":"set","items":[{"id":"2","content":"phase two","status":"completed"}]}`),
		llm.ToolResultMessage("c2", llm.Text(`{"items":[{"id":"2","status":"completed"}]}`)),
		llm.UserMessage(llm.Text("task four: and now the next phase")),
	)
	got = runTodoReminder(t, ctx, stateRoot, next)
	if text := todoReminderSent(t, next, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q", text)
	}
}

func TestSessionTodoReminderStopsWhenAFreshListIsWritten(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-fresh-write"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-6")
	base := msgsAfterClosedList("task two")
	todoReminderSent(t, base, runTodoReminder(t, ctx, stateRoot, base))

	openTodoList(t, stateRoot, sid)
	next := append(base,
		todoWriteMsg("c2", `{"action":"set","items":[{"id":"2","content":"phase two","status":"in_progress"}]}`),
		llm.ToolResultMessage("c2", llm.Text(`{"items":[{"id":"2","status":"in_progress"}]}`)),
	)
	got := runTodoReminder(t, ctx, stateRoot, next)
	todoReminderAbsent(t, next, got)
}

func TestSessionTodoReminderCountsPeerTaskTurns(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-peer-turn"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-7")
	base := append(msgsAfterClosedList("")[:2], llm.Message{
		Role:   llm.RoleUser,
		Parts:  []llm.ContentPart{llm.Text("<cross-session-message from=\"other-agent\">\nnew task\n</cross-session-message>")},
		IsMeta: true,
	})
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("a peer task envelope must count as new work, reminder body=%q", text)
	}

	// An engine reminder alone is not a new task.
	onlyReminder := append(msgsAfterClosedList("")[:2], planReminderMessage("Language server diagnostics changed"))
	todoReminderAbsent(t, onlyReminder, runTodoReminder(t, ctx, stateRoot, onlyReminder))
}

func TestSessionTodoReminderFiresAfterCompactionDroppedTheTodoCalls(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-compacted"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-8")
	// Compaction replaced the history: the writes are gone, the stored list is
	// not, and the summary plus the next task are all the request carries.
	base := []llm.Message{
		llm.UserMessage(llm.Text("Another language model started to solve this problem and produced a summary of its thinking process. You also have access to the state of the tools that were used by that language model.")),
		llm.UserMessage(llm.Text("task two: now do the second phase")),
	}
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q", text)
	}
}

func TestSessionTodoReminderNotAdoptedOnError(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-error"
	closedTodoList(t, stateRoot, sid)
	ctx, sink := todoReminderCtx(t, sid, "run-9")
	base := msgsAfterClosedList("task two")

	inner := &lspRecordingLLM{err: errors.New("provider down")}
	w := wrapSessionTodoReminderLLM(inner, stateRoot)
	if _, err := w.Execute(ctx, base, nil); err == nil {
		t.Fatal("inner error must propagate")
	}
	// A call that produced nothing is never adopted: the orchestration loop
	// takes the sink only after a response, so the exchange that failed leaves
	// the record unconsumed (orchestration_llm.go, "A call that produced
	// nothing returned above with the sink still holding them").
	if adopted := sink.take(); len(adopted) != 1 {
		t.Fatalf("adoptions=%+v want the failed call's reminder still held", adopted)
	}

	// Nothing entered the transcript, so the next request offers the reminder
	// again.
	inner.err = nil
	if _, err := w.Execute(ctx, base, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	todoReminderSent(t, base, inner.gotMsgs)
}

func TestSessionTodoReminderMixedTerminalStatuses(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-mixed-terminal"
	if _, err := state.Replace(stateRoot, sid, []state.Item{
		{ID: "1", Content: "round one step", Status: state.StatusCompleted},
		{ID: "2", Content: "dropped step", Status: state.StatusCancelled},
	}); err != nil {
		t.Fatalf("seed list: %v", err)
	}
	ctx, _ := todoReminderCtx(t, sid, "run-10")
	base := msgsAfterClosedList("task two")
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("completed plus cancelled is a closed list, reminder body=%q", text)
	}
}

func TestSessionTodoReminderIgnoresEnvironmentAddendum(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-environment"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-11")
	env := llm.Message{
		Role:   llm.RoleUser,
		Parts:  []llm.ContentPart{llm.Text(promptCacheEnvironmentPrefix + "project_root: /tmp/x\n</forebrain_environment_context>")},
		IsMeta: true,
	}
	onlyEnv := append(msgsAfterClosedList("")[:2], env)
	todoReminderAbsent(t, onlyEnv, runTodoReminder(t, ctx, stateRoot, onlyEnv))

	withTask := append(append(msgsAfterClosedList("")[:2], env), llm.UserMessage(llm.Text("task two")))
	got := runTodoReminder(t, ctx, stateRoot, withTask)
	if text := todoReminderSent(t, withTask, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q", text)
	}
}

func TestSessionTodoReminderWorkerContinuationShape(t *testing.T) {
	stateRoot := t.TempDir()
	sid := "main:cli-x:run-1:worker-1"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-12")
	base := append(msgsAfterClosedList("")[:2],
		llm.AssistantMessage([]llm.ContentPart{llm.Text("STOPPED: the worker finished its checklist.")}),
		llm.UserMessage(llm.Text("Continue the existing worker task with the follow-up instructions below.\n\nFollow-up instructions:\nREVISION ROUND 1: now do phase two")),
	)
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("a subagent continuation is new work, reminder body=%q", text)
	}
}

func TestSessionTodoReminderReadDoesNotResetDedup(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-read-dedup"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-13")
	base := append(append(msgsAfterClosedList("task two"), followReminderMsg()),
		// A read is not a write: the boundary stays where the list was written.
		todoWriteMsg("c2", `{"action":"list"}`),
		llm.ToolResultMessage("c2", llm.Text(`{"items":[{"id":"1","status":"completed"}]}`)),
		llm.UserMessage(llm.Text("task three: another follow-up")),
	)
	got := runTodoReminder(t, ctx, stateRoot, base)
	todoReminderAbsent(t, base, got)
}

func TestSessionTodoReminderStaleOpenFiresAfterFiveTurns(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-stale-open"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-14")
	base := append(msgsAfterClosedList("")[:2], todoTasks(5)...)
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text, want := todoReminderSent(t, base, got), fmt.Sprintf(sessionTodoUpdateText, 5); text != want {
		t.Fatalf("reminder body=%q\nwant %q", text, want)
	}
}

func TestSessionTodoReminderStaleOpenSilentBeforeFiveTurns(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-stale-open-early"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-15")
	base := append(msgsAfterClosedList("")[:2], todoTasks(4)...)
	got := runTodoReminder(t, ctx, stateRoot, base)
	todoReminderAbsent(t, base, got)
}

func TestSessionTodoReminderStaleOpenRepeatsEveryFiveTurns(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-stale-open-repeat"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-16")
	base := append(msgsAfterClosedList("")[:2], todoTasks(5)...)
	base = append(base, planReminderMessage(fmt.Sprintf(sessionTodoUpdateText, 5)))
	base = append(base, todoTasks(4)...)
	todoReminderAbsent(t, base, runTodoReminder(t, ctx, stateRoot, base))

	next := append(base, llm.UserMessage(llm.Text("task 10: still going")))
	got := runTodoReminder(t, ctx, stateRoot, next)
	if text, want := todoReminderSent(t, next, got), fmt.Sprintf(sessionTodoUpdateText, 10); text != want {
		t.Fatalf("reminder body=%q\nwant %q", text, want)
	}
}

func TestSessionTodoReminderStaleOpenStopsAfterUpdate(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-stale-open-updated"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-17")
	base := append(msgsAfterClosedList("")[:2], todoTasks(5)...)
	base = append(base, planReminderMessage(fmt.Sprintf(sessionTodoUpdateText, 5)))
	// The model answers the reminder by rewriting the list.
	base = append(base,
		todoWriteMsg("c2", `{"action":"set","items":[{"id":"2","content":"new step","status":"in_progress"}]}`),
		llm.ToolResultMessage("c2", llm.Text(`{"items":[{"id":"2","status":"in_progress"}]}`)),
		llm.UserMessage(llm.Text("carry on")),
	)
	got := runTodoReminder(t, ctx, stateRoot, base)
	todoReminderAbsent(t, base, got)
}

func TestSessionTodoReminderStaleAndClosedDoNotCrossTrigger(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-cross-trigger"
	openTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-18")
	base := append(msgsAfterClosedList("")[:2], todoTasks(5)...)
	base = append(base, planReminderMessage(fmt.Sprintf(sessionTodoUpdateText, 5)))
	base = append(base, llm.UserMessage(llm.Text("task 7: still going")))
	todoReminderAbsent(t, base, runTodoReminder(t, ctx, stateRoot, base))

	// The work finished, the list did not: the follow-through nudge is the
	// one that applies now, and the stale update reminder does not count as
	// one.
	closedTodoList(t, stateRoot, sid)
	got := runTodoReminder(t, ctx, stateRoot, base)
	if text := todoReminderSent(t, base, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q", text)
	}
}

func TestSessionTodoReminderClosedReNudgesAfterFiveTurns(t *testing.T) {
	stateRoot, sid := t.TempDir(), "sess-closed-repeat"
	closedTodoList(t, stateRoot, sid)
	ctx, _ := todoReminderCtx(t, sid, "run-19")
	base := append(append(msgsAfterClosedList("task two"), followReminderMsg()), todoTasks(4)...)
	todoReminderAbsent(t, base, runTodoReminder(t, ctx, stateRoot, base))

	next := append(base, llm.UserMessage(llm.Text("task six: still going")))
	got := runTodoReminder(t, ctx, stateRoot, next)
	if text := todoReminderSent(t, next, got); text != sessionTodoFollowThroughText {
		t.Fatalf("reminder body=%q", text)
	}
}

// occupancyFixture seeds a session of rows rows whose measured response sits at
// the head, so a reading that anchors on the last API response has to estimate
// every row after it — the worst case the 5000-row path can be asked for.
func occupancyFixture(tb testing.TB, rows int) *state.SessionStore {
	tb.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(tb.TempDir(), "state.sqlite"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	if err := sess.Ensure(ctx, "bench", "bench"); err != nil {
		tb.Fatal(err)
	}
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, "bench", "seed")
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessageForRun(
		ctx, "bench", run.ID, "assistant", "answer", "msg-0",
		state.ContentPartsJSON(nil, "answer"), "glm-5.3",
		`{"input_tokens":120000,"output_tokens":2000}`, "", "", state.MessageExecTiming{},
	); err != nil {
		tb.Fatal(err)
	}
	rest := make([]llm.Message, 0, rows-1)
	for i := 1; i < rows; i++ {
		text := fmt.Sprintf("row %d ", i) + strings.Repeat("filler ", 40)
		if i%2 == 1 {
			rest = append(rest, llm.UserMessage(llm.Text(text)))
		} else {
			rest = append(rest, llm.AssistantMessage([]llm.ContentPart{llm.Text(text)}))
		}
	}
	if err := sess.AppendNewMessages(ctx, "bench", run.ID, rest, "glm-5.3", ""); err != nil {
		tb.Fatal(err)
	}
	return sess
}

// BenchmarkContextOccupancy5000Rows is the gate on what the footer refresh now
// costs (plan 452): the gauge reads and estimates up to 5000 rows where it used
// to read 400 and stop at the last API response.
func BenchmarkContextOccupancy5000Rows(b *testing.B) {
	sess := occupancyFixture(b, 2000)
	est := llm.EstimatorFor("zhipuai", "glm-5.3")
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := ContextOccupancy(ctx, sess, "bench", est); !ok {
			b.Fatal("ContextOccupancy returned false")
		}
	}
}

// TestContextOccupancyCostAgainstTheOldReading records the baseline the change
// is judged against: the same 2000-row session read the old way and the new
// way, 100 times each, both uncached. It is what justified the package-level
// cache in ContextOccupancy.
func TestContextOccupancyCostAgainstTheOldReading(t *testing.T) {
	sess := occupancyFixture(t, 2000)
	est := llm.EstimatorFor("zhipuai", "glm-5.3")
	ctx := context.Background()

	const iterations = 100
	oldDurations := make([]time.Duration, 0, iterations)
	newDurations := make([]time.Duration, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		turns, err := sess.ListRecentMessages(ctx, "bench", 400)
		if err != nil {
			t.Fatalf("ListRecentMessages: %v", err)
		}
		_ = state.TokenCountFromLastAPIResponse(turns)
		oldDurations = append(oldDurations, time.Since(start))

		start = time.Now()
		turns, err = sess.ListRecentMessages(ctx, "bench", 5000)
		if err != nil {
			t.Fatalf("ListRecentMessages: %v", err)
		}
		_ = state.TokenCountWithEstimationFor(turns, est)
		newDurations = append(newDurations, time.Since(start))
	}
	sort.Slice(oldDurations, func(i, j int) bool { return oldDurations[i] < oldDurations[j] })
	sort.Slice(newDurations, func(i, j int) bool { return newDurations[i] < newDurations[j] })
	t.Logf("400-row reading: p50=%s p99=%s",
		oldDurations[iterations/2], oldDurations[iterations*99/100-1])
	t.Logf("5000-row reading: p50=%s p99=%s",
		newDurations[iterations/2], newDurations[iterations*99/100-1])
}

// TestMiniMaxLoginTokenIsWhatLeavesAfterConnect pins the M plan contract end to
// end: a login-backed MiniMax row configured with no api_key reaches the wire
// with the stored login, and each grant announces the identity its plan bills
// through (the agent product's own headers, or just the CLI grant's agent).
func TestMiniMaxLoginTokenIsWhatLeavesAfterConnect(t *testing.T) {
	for _, tc := range []struct {
		provider    string
		accessToken string
		wantAPIKey  string
		wantAgent   string
		// wantAgentPrefix is checked when the version rides inside the value
		// (the CLI grant announces "mmx-cli/<version>").
		wantAgentPrefix string
		wantAgentID     string
	}{
		{
			provider:    "minimax-mcode",
			accessToken: "mm-access",
			wantAPIKey:  minimax.PlaceholderAPIKey,
			wantAgent:   minimax.UserAgentCode,
			wantAgentID: "main",
		},
		{
			provider:    "minimax-mplan-cn",
			accessToken: "mm-plan",
			// The open-platform surface treats x-api-key as the API-key
			// credential, so the placeholder must not ride along.
			wantAPIKey:      "",
			wantAgentPrefix: minimax.UserAgentPlanPrefix,
		},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("FOREBRAIN_HOME", root)
			identity, region, ok := minimax.ParseProvider(tc.provider)
			if !ok {
				t.Fatalf("%q does not parse", tc.provider)
			}
			if err := minimax.Save(minimax.DefaultPath(root, tc.provider), minimax.Credentials{
				AccessToken:  tc.accessToken,
				RefreshToken: "refresh-token",
				ExpiresAt:    time.Now().Add(2 * time.Hour),
				Identity:     identity,
				Region:       region,
			}); err != nil {
				t.Fatalf("save MiniMax login: %v", err)
			}
			srv, calls := openCodeGateway(t)
			runOpenCodeClient(t, &LLMProviderYAML{
				Provider: tc.provider,
				Model:    "MiniMax-M3.1-Flash",
				BaseURL:  srv.URL,
			})
			got := calls()
			if len(got) != 1 {
				t.Fatalf("requests = %+v, want exactly 1", got)
			}
			if got[0].Path != "/v1/messages" {
				t.Fatalf("path = %q, want the Messages endpoint under the row's base", got[0].Path)
			}
			if got[0].Auth != "Bearer "+tc.accessToken {
				t.Fatalf("Authorization = %q, want the MiniMax login token", got[0].Auth)
			}
			if apiKey := got[0].Header.Get("x-api-key"); apiKey != tc.wantAPIKey {
				t.Fatalf("x-api-key = %q, want %q", apiKey, tc.wantAPIKey)
			}
			switch {
			case tc.wantAgentPrefix != "":
				if !strings.HasPrefix(got[0].Agent, tc.wantAgentPrefix) {
					t.Fatalf("User-Agent = %q, want the %q prefix", got[0].Agent, tc.wantAgentPrefix)
				}
			case got[0].Agent != tc.wantAgent:
				t.Fatalf("User-Agent = %q, want %q", got[0].Agent, tc.wantAgent)
			}
			if agentID := got[0].Header.Get("X-Mavis-Agent-Id"); agentID != tc.wantAgentID {
				t.Fatalf("X-Mavis-Agent-Id = %q, want %q", agentID, tc.wantAgentID)
			}
		})
	}
}

// A MiniMax row without the login says where one comes from, verbatim: the
// sentence a person reads must name the command that fixes it, and only that —
// nothing is stored, so the row must not be blamed for a file that was never
// read.
func TestMiniMaxRowWithoutALoginPointsAtConnect(t *testing.T) {
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	_, err := NewLLMFromYAML(&LLMProviderYAML{
		Provider: "minimax-mcode",
		Model:    "MiniMax-M3.1-Flash",
		BaseURL:  "https://agent.minimax.io/mavis/api/v1/llm",
	})
	if err == nil {
		t.Fatal("err = nil, want a login hint")
	}
	msg := err.Error()
	if !strings.Contains(msg, "login required") || !strings.Contains(msg, "/connect") {
		t.Fatalf("err = %q, want a login hint that names /connect", msg)
	}
	if strings.Contains(msg, "are incomplete") || strings.Contains(msg, ".json") {
		t.Fatalf("err = %q, want no claim about a stored file: nothing is stored", msg)
	}
}

// A surface names a custom row by the provider whose data describes it (owner
// 2026-12-14), so the subagent event and the subagent footer need that
// provider for the row each kind of agent runs on — the same row AgentModel
// names the model of: the conversation's selection for the primary agent and
// a row-less subagent, a typed subagent's own row, the dispatch-time override.
// A row that names no data provider answers "" and is named as before.
func TestAgentModelCatalogProviderNamesTheRowEachAgentRunsOn(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: []appcfg.LLMModelConfig{
		{ID: "conv", Provider: "custom", Model: "minimax-m4", BaseURL: "https://relay-0.test/v1", APIKey: "key", CatalogProvider: "minimax"},
		{ID: "own-row", Provider: "custom", Model: "minimax-m4", BaseURL: "https://relay-1.test/v1", APIKey: "key", CatalogProvider: "autocode"},
		{ID: "override", Provider: "custom", Model: "step-5", BaseURL: "https://relay-2.test/v1", APIKey: "key", CatalogProvider: "stepfun"},
		{ID: "bare", Provider: "custom", Model: "bare-model", BaseURL: "https://relay-3.test/v1", APIKey: "key"},
	}, Agents: appcfg.AgentsSection{SubagentModels: map[string]appcfg.SubagentConfig{"explore": {Model: "own-row"}},
		Definitions: map[string]appcfg.AgentDefinition{
			"main":            {DefaultModel: "conv"},
			"explore":         {},
			"general-purpose": {},
		},
	}}
	r := &Runner{Deps: (&Deps{}).WithConfig(cfg)}

	cases := []struct {
		name    string
		sub     *agent.HistoryEntry
		wantRow string
		want    string
	}{
		{"the primary agent", nil, "conv", "minimax"},
		{"a fork of the conversation", &agent.HistoryEntry{AgentKind: "fork"}, "conv", "minimax"},
		{"a typed subagent with no row of its own", &agent.HistoryEntry{AgentKind: "typed", AgentType: "general-purpose"}, "conv", "minimax"},
		{"a typed subagent with its own row", &agent.HistoryEntry{AgentKind: "typed", AgentType: "explore"}, "own-row", "autocode"},
		// The dispatch records the row it picked on the entry, beside the pair.
		{"a dispatch-time override", &agent.HistoryEntry{AgentKind: "typed", AgentType: "plan-reviewer", ModelID: "override", ModelProvider: "custom", Model: "step-5"}, "override", "stepfun"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if row := AgentModelRow(r, "session-1", tc.sub); row != tc.wantRow {
				t.Fatalf("row = %q, want %q", row, tc.wantRow)
			}
			if got := AgentModelCatalogProvider(r, "session-1", tc.sub); got != tc.want {
				t.Fatalf("catalog provider = %q, want %q", got, tc.want)
			}
		})
	}

	// A custom row naming no data provider answers nothing, and a runner with
	// no configuration answers nothing: the surface keeps the row's provider.
	if got := AgentModelCatalogProvider(&Runner{}, "session-1", nil); got != "" {
		t.Fatalf("a runner with no configuration answered %q", got)
	}
	bare := &appcfg.Root{LLMModels: cfg.LLMModels, Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "bare"},
	}}}
	if got := AgentModelCatalogProvider(&Runner{Deps: (&Deps{}).WithConfig(bare)}, "session-1", nil); got != "" {
		t.Fatalf("a row naming no data provider answered %q", got)
	}
}

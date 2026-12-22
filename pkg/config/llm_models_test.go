package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"go.yaml.in/yaml/v3"
)

// TestNormalizeLLMModelIdentity pins the one identity form the table's unique
// index and every lookup share, including the protocol default an empty
// api_path fills in.
func TestNormalizeLLMModelIdentity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, provider, model, baseURL, apiPath string
		wantProvider, wantModel, wantBase, want string
	}{
		{"provider case-folded", "OpenAI", "gpt-4o", "https://a.test", "/responses", "openai", "gpt-4o", "https://a.test", "/responses"},
		{"trailing slashes", "openai", " gpt-4o ", " https://a.test///", "/responses/", "openai", "gpt-4o", "https://a.test", "/responses"},
		{"leading slash added", "openai", "gpt-4o", "https://a.test", "responses", "openai", "gpt-4o", "https://a.test", "/responses"},
		{"model case kept", "openai", "GPT-4o", "", "", "openai", "GPT-4o", "", "/chat/completions"},
		{"api-key provider default", "deepseek", "deepseek-chat", "https://d.test", "", "deepseek", "deepseek-chat", "https://d.test", "/chat/completions"},
		{"anthropic default", "anthropic", "claude-a", "https://x.test", "", "anthropic", "claude-a", "https://x.test", "/v1/messages"},
		{"minimax default", "minimax", "m1", "https://x.test", "", "minimax", "m1", "https://x.test", "/v1/messages"},
		{"chatgpt keeps empty", "chatgpt", "gpt-5", "https://x.test", "", "chatgpt", "gpt-5", "https://x.test", ""},
		{"opencode-go keeps empty", "opencode-go", "m1", "https://x.test", "", "opencode-go", "m1", "https://x.test", ""},
		{"empty provider stays empty", "", "", "", "", "", "", "", ""},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			provider, model, baseURL, apiPath := NormalizeLLMModelIdentity(c.provider, c.model, c.baseURL, c.apiPath)
			if provider != c.wantProvider || model != c.wantModel || baseURL != c.wantBase || apiPath != c.want {
				t.Fatalf("NormalizeLLMModelIdentity(%q, %q, %q, %q) = (%q, %q, %q, %q), want (%q, %q, %q, %q)",
					c.provider, c.model, c.baseURL, c.apiPath,
					provider, model, baseURL, apiPath,
					c.wantProvider, c.wantModel, c.wantBase, c.want)
			}
		})
	}
}

// modelViewFixture is the install two table rows and the per-type rows compose
// to: rows llm-1/llm-2, a definition naming one of them, and a built-in
// subagent type with a global row of its own.
func modelViewFixture() Root {
	return Root{
		LLMModels: []LLMModelConfig{
			{ID: "llm-1", Provider: "openai", Model: "gpt-4o", BaseURL: "https://table.test", APIKey: "table-key"},
			{ID: "llm-2", Provider: "anthropic", Model: "claude-a", BaseURL: "https://table.test", APIKey: "table-key-2"},
			{ID: "llm-3", Provider: "deepseek", Model: "deepseek-chat", BaseURL: "https://deepseek.test"},
		},
		Agents: AgentsSection{
			Definitions: map[string]AgentDefinition{
				"main":   {},
				"worker": {DefaultModel: "llm-2"},
			},
			SubagentModels: map[string]SubagentConfig{
				"explore": {Model: "llm-3", ReasoningEffort: "high"},
			},
		},
	}
}

// TestConfiguredLLMs pins the view: the table's rows in stored order, one entry
// per identity, and a copy whose mutation leaves the root alone.
func TestConfiguredLLMs(t *testing.T) {
	t.Parallel()
	cfg := modelViewFixture()
	view := ConfiguredLLMs(&cfg)
	if len(view) != 3 {
		t.Fatalf("ConfiguredLLMs = %d entries (%+v), want 3", len(view), view)
	}
	if view[0].ID != "llm-1" || view[0].Provider != "openai" || view[0].Model != "gpt-4o" || view[0].BaseURL != "https://table.test" {
		t.Fatalf("view[0] = %+v, want the first table row", view[0])
	}
	if view[2].ID != "llm-3" || view[2].Model != "deepseek-chat" || view[2].APIPath != "/chat/completions" {
		t.Fatalf("view[2] = %+v, want the third row with its protocol path", view[2])
	}
	duplicated := cfg
	duplicated.LLMModels = append(append([]LLMModelConfig(nil), cfg.LLMModels...), LLMModelConfig{
		ID: "llm-dup", Provider: "OpenAI", Model: " gpt-4o ", BaseURL: "https://table.test/",
	})
	if got := ConfiguredLLMs(&duplicated); len(got) != 3 {
		t.Fatalf("ConfiguredLLMs with a duplicate identity = %d entries (%+v), want 3", len(got), got)
	}
	if got := ConfiguredLLMs(&Root{}); len(got) != 0 {
		t.Fatalf("ConfiguredLLMs(empty root) = %+v, want none", got)
	}
	// The caller's copy is its own: mutating one entry leaves the root alone.
	view[0].APIKey = "mutated"
	if cfg.LLMModels[0].APIKey != "table-key" {
		t.Fatal("ConfiguredLLMs aliases the root's model rows")
	}
}

// TestEffectiveDefaultLLMFor pins the whole fall-back chain an empty model
// selection walks for a primary agent and for a built-in subagent type.
func TestEffectiveDefaultLLMFor(t *testing.T) {
	t.Parallel()
	// A definition naming a row id.
	fixture := modelViewFixture()
	if got := EffectiveDefaultLLMFor(&fixture, "worker"); got == nil || got.ID != "llm-2" || got.Model != "claude-a" {
		t.Fatalf("default_model naming a row = %+v, want llm-2 anthropic/claude-a", got)
	}

	// A built-in subagent type reads its global row, with the type's own
	// reasoning effort applied on top of the row.
	if got := EffectiveDefaultLLMFor(&fixture, "explore"); got == nil || got.ID != "llm-3" {
		t.Fatalf("subagent type row = %+v, want llm-3", got)
	}
	if got := ReasoningEffort(EffectiveDefaultLLMFor(&fixture, "explore").Params); got != "high" {
		t.Fatalf("subagent type effort = %q, want the type's own high", got)
	}

	// Nothing of its own: main's choice.
	fromMain := modelViewFixture()
	fromMain.Agents.Definitions["main"] = AgentDefinition{DefaultModel: "llm-1"}
	fromMain.Agents.Definitions["worker"] = AgentDefinition{}
	if got := EffectiveDefaultLLMFor(&fromMain, "worker"); got == nil || got.ID != "llm-1" {
		t.Fatalf("worker inheriting main's choice = %+v, want llm-1", got)
	}
	// An unknown agent answers the same way: main's choice decides.
	if got := EffectiveDefaultLLMFor(&fromMain, "nobody"); got == nil || got.ID != "llm-1" {
		t.Fatalf("undefined agent = %+v, want main's choice llm-1", got)
	}

	// Nothing configured anywhere but rows: the view's first row.
	rowsOnly := modelViewFixture()
	rowsOnly.Agents.Definitions["worker"] = AgentDefinition{}
	if got := EffectiveDefaultLLMFor(&rowsOnly, "worker"); got == nil || got.ID != "llm-1" {
		t.Fatalf("nothing named anywhere but rows = %+v, want the view's first row llm-1", got)
	}

	// A row id nobody carries is skipped (the model page may delete it), and
	// the next choice stands.
	danglingID := modelViewFixture()
	danglingID.Agents.Definitions["worker"] = AgentDefinition{DefaultModel: "llm-gone"}
	danglingID.Agents.Definitions["main"] = AgentDefinition{DefaultModel: "llm-3"}
	if got := EffectiveDefaultLLMFor(&danglingID, "worker"); got == nil || got.ID != "llm-3" {
		t.Fatalf("dangling row id = %+v, want the fall-back to main's llm-3", got)
	}

	// A legacy label nothing carries means "unset": the agent follows the
	// global default instead of refusing to run (owner 2026-11-16).
	danglingLabel := modelViewFixture()
	danglingLabel.Agents.Definitions["worker"] = AgentDefinition{DefaultModel: "openai/not-configured"}
	if got := EffectiveDefaultLLMFor(&danglingLabel, "worker"); got == nil || got.ID != "llm-1" {
		t.Fatalf("dangling label = %+v, want the view's first row llm-1", got)
	}

	// A label a row still carries keeps naming that row.
	label := modelViewFixture()
	label.Agents.Definitions["worker"] = AgentDefinition{DefaultModel: "Anthropic/claude-a"}
	if got := EffectiveDefaultLLMFor(&label, "worker"); got == nil || got.ID != "llm-2" {
		t.Fatalf("resolvable label = %+v, want llm-2", got)
	}

	// An install with no models configured and nothing named.
	if got := EffectiveDefaultLLMFor(&Root{}, "main"); got != nil {
		t.Fatalf("empty install = %+v, want nil", got)
	}
}

// TestHasOwnModelChoice pins what makes a key "have a choice of its own": a
// default_model reference, or a subagent type's global row.
func TestHasOwnModelChoice(t *testing.T) {
	t.Parallel()
	cfg := modelViewFixture()
	if !HasOwnModelChoice(&cfg, "worker") {
		t.Fatal("worker names a default_model but reports no own choice")
	}
	if !HasOwnModelChoice(&cfg, "explore") {
		t.Fatal("explore names a global row but reports no own choice")
	}
	if HasOwnModelChoice(&cfg, "main") {
		t.Fatal("main names nothing but reports an own choice")
	}
	empty := Root{Agents: AgentsSection{
		Definitions:    map[string]AgentDefinition{"explore": {}},
		SubagentModels: map[string]SubagentConfig{"explore": {}},
	}}
	if HasOwnModelChoice(&empty, "explore") {
		t.Fatal("a subagent type with no global row reports an own choice")
	}
}

// TestResolveModelRef pins that a reference names exactly one row: by id when
// two rows share a provider and model, by label against the whole view, and
// never by a value nothing carries.
func TestResolveModelRef(t *testing.T) {
	t.Parallel()
	cfg := Root{
		LLMModels: []LLMModelConfig{
			{ID: "llm-a", Provider: "openai", Model: "gpt-4o", BaseURL: "https://a.test"},
			{ID: "llm-b", Provider: "openai", Model: "gpt-4o", BaseURL: "https://b.test"},
		},
		Agents: AgentsSection{Definitions: map[string]AgentDefinition{"main": {}, "worker": {}}},
	}
	if got, ok := ResolveModelRef(&cfg, "worker", "llm-a"); !ok || got.BaseURL != "https://a.test" {
		t.Fatalf("ref llm-a = %+v ok=%v, want the a-endpoint row", got, ok)
	}
	if got, ok := ResolveModelRef(&cfg, "worker", "llm-b"); !ok || got.BaseURL != "https://b.test" {
		t.Fatalf("ref llm-b = %+v ok=%v, want the b-endpoint row", got, ok)
	}
	// A label is still resolvable, case-insensitively, by the first match.
	if got, ok := ResolveModelRef(&cfg, "main", "OpenAI/gpt-4o"); !ok || got.ID != "llm-a" {
		t.Fatalf("label = %+v ok=%v, want the view's first match llm-a", got, ok)
	}
	if _, ok := ResolveModelRef(&cfg, "main", "llm-gone"); ok {
		t.Fatal("a reference no row carries resolved")
	}
	if _, ok := ResolveModelRef(&cfg, "main", "openai/gone"); ok {
		t.Fatal("a label no entry carries resolved")
	}
}

// TestValidateSubagentModels pins the one verdict the per-type global rows get:
// only a public built-in may carry one, its model has to be a configured model,
// and an effort means nothing without a model.
func TestValidateSubagentModels(t *testing.T) {
	t.Parallel()
	resolves := func(ref string) bool { return ref == "llm-1" }
	cases := []struct {
		name    string
		models  map[string]SubagentConfig
		wantErr bool
	}{
		{"empty section", nil, false},
		{"row naming a configured model", map[string]SubagentConfig{"explore": {Model: "llm-1"}}, false},
		{"row left unset", map[string]SubagentConfig{"explore": {}}, false},
		{"effort with a model", map[string]SubagentConfig{"plan": {Model: "llm-1", ReasoningEffort: "high"}}, false},
		{"unknown model", map[string]SubagentConfig{"explore": {Model: "llm-gone"}}, true},
		{"effort without a model", map[string]SubagentConfig{"explore": {ReasoningEffort: "high"}}, true},
		{"custom name", map[string]SubagentConfig{"my-helper": {Model: "llm-1"}}, true},
		{"system name", map[string]SubagentConfig{"goal-evaluator": {Model: "llm-1"}}, true},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateSubagentModels(c.models, resolves)
			if (err != nil) != c.wantErr {
				t.Fatalf("ValidateSubagentModels(%v) err = %v, want error %v", c.models, err, c.wantErr)
			}
		})
	}
}

// TestModelDefaultAgentsNamesTheAgentsThatRunOnTheRow pins the projection the
// delete guard reads (plan 345): a display name when the definition carries
// one, its key otherwise, sorted, and nothing for a reference that is not a
// default_model — a subagent's own model never makes a row a default.
func TestModelDefaultAgentsNamesTheAgentsThatRunOnTheRow(t *testing.T) {
	t.Parallel()
	root := &Root{Agents: AgentsSection{
		Definitions: map[string]AgentDefinition{
			"main":   {Primary: true, DisplayName: "Main agent", DefaultModel: "row-1"},
			"worker": {DefaultModel: "row-1"},
			"other":  {DefaultModel: "row-2"},
			"scout":  {Subagents: []SubagentConfig{{Name: "scout", Model: "row-1"}}},
		},
	}}
	got := ModelDefaultAgents(root, "row-1")
	if len(got) != 2 || got[0] != "Main agent" || got[1] != "worker" {
		t.Fatalf("ModelDefaultAgents(row-1) = %v, want [Main agent worker]", got)
	}
	if got := ModelDefaultAgents(root, "row-2"); len(got) != 1 || got[0] != "other" {
		t.Fatalf("ModelDefaultAgents(row-2) = %v, want [other]", got)
	}
	if got := ModelDefaultAgents(root, "row-3"); len(got) != 0 {
		t.Fatalf("ModelDefaultAgents(row-3) = %v, want nothing", got)
	}
	if got := ModelDefaultAgents(nil, "row-1"); got != nil {
		t.Fatalf("nil root = %v, want nil", got)
	}
	if got := ModelDefaultAgents(root, "   "); got != nil {
		t.Fatalf("blank id = %v, want nil", got)
	}
}

// TestModelPinsNamesTheSettingsThatMustResolve pins the pin projection that
// refines the delete guard (plan 345): every reference the loader requires to
// resolve is named as a kind and the name it applies to, sorted by the English
// label, and an agent's default_model — the runtime skips it — is not a pin.
func TestModelPinsNamesTheSettingsThatMustResolve(t *testing.T) {
	t.Parallel()
	root := &Root{Agents: AgentsSection{
		Definitions: map[string]AgentDefinition{
			"main": {Primary: true, DefaultModel: "row-1", Subagents: []SubagentConfig{
				{Name: "repo-auditor", SystemPrompt: "audit", Model: "row-1"},
				{Name: "notes", SystemPrompt: "keep notes", Model: "row-2"},
			}},
		},
		SubagentModels:   map[string]SubagentConfig{"explore": {Model: "row-1"}},
		PlanReviewer:     SubagentConfig{Model: "row-1"},
		GoalEvaluator:    SubagentConfig{Model: "row-1"},
		PromptSuggestion: SubagentConfig{Model: "row-1"},
	}}
	want := []ModelPin{
		{Kind: ModelPinGoalEvaluator},
		{Kind: ModelPinPromptSuggestion},
		{Kind: ModelPinPlanReview},
		{Kind: ModelPinSubagent, Name: "explore"},
		{Kind: ModelPinSubagent, Name: "repo-auditor"},
	}
	if got := ModelPins(root, "row-1"); !slices.Equal(got, want) {
		t.Fatalf("ModelPins(row-1) = %v, want %v", got, want)
	}
	if got := ModelPins(root, "row-2"); len(got) != 1 || got[0] != (ModelPin{Kind: ModelPinSubagent, Name: "notes"}) {
		t.Fatalf("ModelPins(row-2) = %v, want [subagent notes]", got)
	}
	// A subagent role definition's own model is judged by the loader like a
	// per-agent entry's (validateDefinitionRoles), so it pins the row too — a
	// primary definition's model field is never read there, so it pins nothing.
	role := &Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
		"main":         {Primary: true},
		"code-auditor": {SystemPrompt: "audit the repo", Model: "row-1"},
	}}}
	if got := ModelPins(role, "row-1"); len(got) != 1 || got[0] != (ModelPin{Kind: ModelPinSubagent, Name: "code-auditor"}) {
		t.Fatalf("ModelPins(role's own model) = %v, want [subagent code-auditor]", got)
	}
	primaryOwn := &Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
		"main":   {Primary: true, Model: "row-1"},
		"worker": {Primary: true, Model: "row-1"},
	}}}
	if got := ModelPins(primaryOwn, "row-1"); len(got) != 0 {
		t.Fatalf("ModelPins(a primary's own model) = %v, want nothing: the loader never reads it", got)
	}
	if got := ModelPins(nil, "row-1"); got != nil {
		t.Fatalf("nil root = %v, want nil", got)
	}
	if got := ModelPins(root, "  "); got != nil {
		t.Fatalf("blank id = %v, want nil", got)
	}
}

// TestModelPinEnglish pins the one English rendering of a pin (plan 347): the
// terminal and the API's English sentence both say this label, so a surface
// cannot spell the facts a third way.
func TestModelPinEnglish(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pin  ModelPin
		want string
	}{
		{ModelPin{Kind: ModelPinPlanReview}, "plan review"},
		{ModelPin{Kind: ModelPinGoalEvaluator}, "goal evaluator"},
		{ModelPin{Kind: ModelPinPromptSuggestion}, "next-step suggestion"},
		{ModelPin{Kind: ModelPinSubagent, Name: "explore"}, "subagent explore"},
		{ModelPin{Kind: ModelPinSubagent, Name: "  explore  "}, "subagent explore"},
		{ModelPin{Kind: ModelPinSubagent}, "subagent"},
	}
	for _, c := range cases {
		if got := c.pin.English(); got != c.want {
			t.Fatalf("ModelPin%+v.English() = %q, want %q", c.pin, got, c.want)
		}
	}
}

// TestDanglingReferencesTheLoaderRefusesAreExactlyThePinnedOnes is the
// characterization test that keeps the two lists honest (plan 345): every
// reference ModelPins names is one the loader refuses once the row is gone,
// and every reference the loader tolerates — an agent's default_model, a memory
// stage's model — is one ModelPins leaves alone. A new strict reference in
// pkg/config has to add its shape here, not widen the guard by guesswork.
func TestDanglingReferencesTheLoaderRefusesAreExactlyThePinnedOnes(t *testing.T) {
	t.Parallel()
	dangling := "llm-deleted-row"
	cases := []struct {
		name string
		doc  string
		root Root
		pin  bool
	}{
		{
			name: "subagent type row",
			doc: "agents:\n  definitions:\n    main:\n      primary: true\n" +
				"  subagent_models:\n    explore:\n      model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{SubagentModels: map[string]SubagentConfig{"explore": {Model: dangling}}}},
			pin:  true,
		},
		{
			name: "plan review",
			doc:  "agents:\n  plan_reviewer:\n    model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{PlanReviewer: SubagentConfig{Model: dangling}}},
			pin:  true,
		},
		{
			name: "goal evaluator",
			doc:  "agents:\n  goal_evaluator:\n    model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{GoalEvaluator: SubagentConfig{Model: dangling}}},
			pin:  true,
		},
		{
			name: "next-step suggestion",
			doc:  "agents:\n  prompt_suggestion:\n    model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{PromptSuggestion: SubagentConfig{Model: dangling}}},
			pin:  true,
		},
		{
			name: "custom subagent pin",
			doc: "agents:\n  definitions:\n    main:\n      primary: true\n      subagents:\n" +
				"        - name: repo-auditor\n          system_prompt: audit\n          model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
				"main": {Primary: true, Subagents: []SubagentConfig{{Name: "repo-auditor", SystemPrompt: "audit", Model: dangling}}},
			}}},
			pin: true,
		},
		{
			name: "subagent role's own model",
			doc: "agents:\n  definitions:\n    main:\n      primary: true\n" +
				"    code-auditor:\n      system_prompt: audit\n      model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
				"main":         {Primary: true},
				"code-auditor": {SystemPrompt: "audit", Model: dangling},
			}}},
			pin: true,
		},
		{
			name: "agent default_model is skipped, not refused",
			doc:  "agents:\n  definitions:\n    main:\n      primary: true\n      default_model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
				"main": {Primary: true, DefaultModel: dangling},
			}}},
		},
		{
			// validateDefinitionRoles skips every effective primary before it
			// judges the body, so a primary's own model field is never read.
			name: "a primary agent's own model is skipped, not refused",
			doc:  "agents:\n  definitions:\n    main:\n      primary: true\n      model: " + dangling + "\n",
			root: Root{Agents: AgentsSection{Definitions: map[string]AgentDefinition{
				"main": {Primary: true, Model: dangling},
			}}},
		},
		{
			name: "a memory stage's model is skipped, not refused",
			doc:  "memories:\n  extract_model: " + dangling + "\n  consolidation_model: " + dangling + "\n",
			root: Root{Memories: MemorySection{ExtractModel: dangling, ConsolidationModel: dangling}},
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pins := ModelPins(&c.root, dangling)
			if c.pin != (len(pins) > 0) {
				t.Fatalf("ModelPins = %v, want a pin: %v", pins, c.pin)
			}
			_, err := ParseRootYAML([]byte(c.doc))
			if c.pin {
				if err == nil {
					t.Fatalf("the loader accepted a dangling reference ModelPins names: %s", c.doc)
				}
				if !strings.Contains(err.Error(), "must be provider/model") {
					t.Fatalf("loader refused with %q, want a provider/model sentence", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the loader refused a dangling reference ModelPins leaves alone: %v\n%s", err, c.doc)
			}
		})
	}
}

// TestConfiguredLLMsAppliesTheRowsOwnCaps pins the two row-level values that
// reach a client: the default reasoning effort (only when the params do not
// already name one) and the exact output limit.
func TestConfiguredLLMsAppliesTheRowsOwnCaps(t *testing.T) {
	maxOutput := int64(20000)
	root := &Root{LLMModels: []LLMModelConfig{
		{
			ID: "llm-effort", Provider: "zhipuai", Model: "glm-5.3", BaseURL: "https://api.z.ai/api/paas/v4",
			Caps: LLMModelCaps{DefaultEffort: "High", MaxOutput: &maxOutput},
		},
		{
			ID: "llm-explicit", Provider: "zhipuai", Model: "glm-5.3-flash", BaseURL: "https://api.z.ai/api/paas/v4",
			Params: WithReasoningEffort(nil, "low"),
			Caps:   LLMModelCaps{DefaultEffort: "high"},
		},
	}}
	view := ConfiguredLLMs(root)
	if len(view) != 2 {
		t.Fatalf("view = %+v", view)
	}
	if got := ReasoningEffort(view[0].Params); got != "high" {
		t.Fatalf("row default effort = %q, want the row's default applied (normalized)", got)
	}
	if view[0].MaxOutputTokens != 20000 {
		t.Fatalf("MaxOutputTokens = %d, want the row's own limit", view[0].MaxOutputTokens)
	}
	// An explicit effort in the params is a concrete choice and wins.
	if got := ReasoningEffort(view[1].Params); got != "low" {
		t.Fatalf("explicit effort = %q, want it untouched by the row's default", got)
	}
	if view[1].MaxOutputTokens != 0 {
		t.Fatalf("MaxOutputTokens = %d, want 0 when the row names none", view[1].MaxOutputTokens)
	}
}

// TestProviderFromModelRowCapsOutputAtCatalogLimit pins limit.output as the
// hard ceiling on a row's output budget: a row may exceed the 32000 default,
// never the vendor maximum.
func TestProviderFromModelRowCapsOutputAtCatalogLimit(t *testing.T) {
	maxOutput := func(v int64) *int64 { return &v }
	for _, tc := range []struct {
		name string
		row  LLMModelConfig
		want int64
	}{
		{
			name: "above catalog maximum is capped",
			row:  LLMModelConfig{Provider: "zhipuai", Model: "glm-5.4", Caps: LLMModelCaps{MaxOutput: maxOutput(256000)}},
			want: 131072,
		},
		{
			name: "below catalog maximum is kept",
			row:  LLMModelConfig{Provider: "zhipuai", Model: "glm-5.4", Caps: LLMModelCaps{MaxOutput: maxOutput(50000)}},
			want: 50000,
		},
		{
			name: "equal to catalog maximum is kept",
			row:  LLMModelConfig{Provider: "zhipuai", Model: "glm-5.4", Caps: LLMModelCaps{MaxOutput: maxOutput(131072)}},
			want: 131072,
		},
		{
			name: "unknown model is uncapped",
			row:  LLMModelConfig{Provider: "acme", Model: "no-such-plan564-model", Caps: LLMModelCaps{MaxOutput: maxOutput(256000)}},
			want: 256000,
		},
		{
			name: "catalog entry without output limit keeps row value",
			row:  LLMModelConfig{Provider: "alibaba", Model: "qwen-image-2.1", Caps: LLMModelCaps{MaxOutput: maxOutput(256000)}},
			want: 256000,
		},
		{
			name: "custom row with CatalogProvider is capped",
			row: LLMModelConfig{
				Provider: CustomProvider, Model: "glm-5.4", CatalogProvider: "zhipuai",
				Caps: LLMModelCaps{MaxOutput: maxOutput(256000)},
			},
			want: 131072,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProviderFromModelRow(tc.row); got.MaxOutputTokens != tc.want {
				t.Fatalf("MaxOutputTokens = %d, want %d", got.MaxOutputTokens, tc.want)
			}
		})
	}

	t.Run("row override does not become the ceiling", func(t *testing.T) {
		configured := int64(256000)
		llm.SetModelOverrides(
			map[string]llm.ModelOverride{"glm54-row": {MaxOutput: &configured}},
			map[string]string{"glm54-row": llm.JoinProviderModel("zhipuai", "glm-5.4")},
		)
		t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })

		// Precondition: Lookup layers the row override on, so it would answer
		// 256000 if ProviderFromModelRow mistakenly called it.
		if hit, ok := llm.Lookup("zhipuai", "glm-5.4"); !ok || hit.DefaultMaxTokens != 256000 {
			t.Fatalf("llm.Lookup = (%d, %v), want installed row override 256000", hit.DefaultMaxTokens, ok)
		}
		got := ProviderFromModelRow(LLMModelConfig{
			ID: "glm54-row", Provider: "zhipuai", Model: "glm-5.4",
			Caps: LLMModelCaps{MaxOutput: &configured},
		})
		if got.MaxOutputTokens != 131072 {
			t.Fatalf("MaxOutputTokens = %d, want catalog ceiling 131072 despite row override", got.MaxOutputTokens)
		}
	})
}

// TestProviderFromModelRowDropsADefaultTheCatalogDoesNotOffer pins the
// request-parameter half of the catalog-hit rule: a model models.json
// describes offers the levels the catalog lists alone (owner 2026-12-05), so
// a stored default the catalog does not list for it — a leftover from a
// hand-ticked list that rule retired — is not sent. A row the catalog does
// not describe, a model only the built-in table knows and a login-backed
// provider's row keep the stored default. A row that turned thinking off
// offers no level at all, whatever the catalog lists: the runtime sends none
// for it, so the request must not carry one.
func TestProviderFromModelRowDropsADefaultTheCatalogDoesNotOffer(t *testing.T) {
	cat, err := llm.Parse([]byte(`{
	"zhipuai/toggle-model": {"id":"zhipuai/toggle-model","limit":{"context":1000,"output":100},"reasoning":true,
		"reasoning_options":[{"type":"toggle"}]},
	"zhipuai/level-model": {"id":"zhipuai/level-model","limit":{"context":1000,"output":100},"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["low","high","max"]}]},
	"openai/plain-model": {"id":"openai/plain-model","limit":{"context":1000,"output":100}}
}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() {
		// The TestMain installed the repository's own catalog; put it back.
		if data, err := llm.RepoModelsJSONForTest(); err == nil {
			if repo, err := llm.Parse(data); err == nil {
				llm.SetGlobalCatalogForTest(repo)
			}
		}
	})

	no := false
	for _, tc := range []struct {
		name string
		row  LLMModelConfig
		want string
	}{
		{"a hit whose catalog lists no discrete level", LLMModelConfig{
			ID: "r1", Provider: "zhipuai", Model: "toggle-model", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			Caps: LLMModelCaps{DefaultEffort: "high"},
		}, ""},
		{"a hit whose catalog says nothing about reasoning", LLMModelConfig{
			ID: "r2", Provider: "openai", Model: "plain-model", BaseURL: "https://api.openai.com/v1",
			Caps: LLMModelCaps{DefaultEffort: "medium"},
		}, ""},
		{"a hit whose catalog lists the stored level", LLMModelConfig{
			ID: "r3", Provider: "zhipuai", Model: "level-model", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			Caps: LLMModelCaps{DefaultEffort: "Max"},
		}, "max"},
		{"a hit whose catalog does not list the stored level", LLMModelConfig{
			ID: "r4", Provider: "zhipuai", Model: "level-model", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			Caps: LLMModelCaps{DefaultEffort: "medium"},
		}, ""},
		{"a model the catalog does not describe", LLMModelConfig{
			ID: "r5", Provider: "acme", Model: "vendor-model", BaseURL: "https://llm.example.com",
			Caps: LLMModelCaps{DefaultEffort: "high"},
		}, "high"},
		{"a model only the built-in table knows", func() LLMModelConfig {
			llm.SetBuiltinModels("acme", []llm.Model{{ID: "plan-model"}})
			t.Cleanup(func() { llm.SetBuiltinModels("acme", nil) })
			return LLMModelConfig{
				ID: "r6", Provider: "acme", Model: "plan-model", BaseURL: "https://llm.example.com",
				Caps: LLMModelCaps{DefaultEffort: "high"},
			}
		}(), "high"},
		{"a hit whose row turned thinking off", LLMModelConfig{
			ID: "r7", Provider: "zhipuai", Model: "level-model", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
			Caps: LLMModelCaps{Reasoning: &no, DefaultEffort: "high"},
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReasoningEffort(ProviderFromModelRow(tc.row).Params); got != tc.want {
				t.Fatalf("request effort = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestConfiguredLLMsCarriesNoQuota pins the runtime-only mark plan 500 adds:
// a row whose subscription reported the account out of quota keeps its entry
// in the view (resolution and execution read the same view), carrying the
// mark the pickers filter by — and the mark never reaches the file, because
// it is a judgment recomputed at every composition, not configuration.
func TestConfiguredLLMsCarriesNoQuota(t *testing.T) {
	t.Parallel()
	cfg := Root{LLMModels: []LLMModelConfig{
		{ID: "llm-1", Provider: "zcode-start-plan", Model: "GLM-5.4", BaseURL: "https://zcode.test"},
		{ID: "llm-2", Provider: "zcode-start-plan", Model: "GLM-5.3-Flash", BaseURL: "https://zcode.test", NoQuota: true},
	}}
	view := ConfiguredLLMs(&cfg)
	if len(view) != 2 {
		t.Fatalf("ConfiguredLLMs = %d entries (%+v), want 2 — the mark hides nothing here", len(view), view)
	}
	if view[0].NoQuota {
		t.Fatalf("entry %s carries the mark unearned: %+v", view[0].ID, view[0])
	}
	if !view[1].NoQuota {
		t.Fatalf("the out-of-quota row's entry lost the mark: %+v", view[1])
	}

	// The projection every reader of a live row shares carries it too.
	if row := ProviderFromModelRow(cfg.LLMModels[1]); !row.NoQuota {
		t.Fatalf("ProviderFromModelRow = %+v, want the mark carried", row)
	}

	// yaml and json round trips: the mark is runtime-only, so a file the
	// operator wrote never grows a no_quota key from it.
	entry := AgentLLMProviderConfig{Provider: "zcode-start-plan", Model: "GLM-5.4", NoQuota: true}
	body, err := yaml.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), "no_quota") || strings.Contains(string(body), "NoQuota") {
		t.Fatalf("the mark leaked into yaml:\n%s", body)
	}
	var back AgentLLMProviderConfig
	if err := yaml.Unmarshal(body, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.NoQuota {
		t.Fatal("yaml carried the mark back in")
	}
	jsonBody, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	if strings.Contains(string(jsonBody), "no_quota") {
		t.Fatalf("the mark leaked into json: %s", jsonBody)
	}
}

// noQuotaDefaultFixture is the fixture the plan-504 default-resolution cases
// share: three rows in creation order and no references, so every case adds
// exactly the reference it studies.
func noQuotaDefaultFixture() Root {
	return Root{
		LLMModels: []LLMModelConfig{
			{ID: "llm-1", Provider: "openai", Model: "gpt-4o", BaseURL: "https://table.test"},
			{ID: "llm-2", Provider: "anthropic", Model: "claude-a", BaseURL: "https://table.test"},
			{ID: "llm-3", Provider: "deepseek", Model: "deepseek-chat", BaseURL: "https://deepseek.test"},
		},
		Agents: AgentsSection{
			Definitions:    map[string]AgentDefinition{"main": {}, "worker": {}},
			SubagentModels: map[string]SubagentConfig{"explore": {}},
		},
	}
}

// markSpent flags the named rows with the NoQuota mark, the way the
// composition's backer does before every read.
func markSpent(cfg Root, ids ...string) Root {
	for i := range cfg.LLMModels {
		for _, id := range ids {
			if cfg.LLMModels[i].ID == id {
				cfg.LLMModels[i].NoQuota = true
			}
		}
	}
	return cfg
}

// TestEffectiveDefaultLLMForSkipsNoQuotaRows pins what the plan-500 mark does
// to the default resolution (plan 504): a row without quota leaves the answer
// to the next choice — a reference to it is undecided, not dangling — a label
// that names several rows takes the first one with quota, and the first-row
// fallback takes the first row that can still run, or the first row at all
// when every row is spent (nil would send the install to the setup wizard).
func TestEffectiveDefaultLLMForSkipsNoQuotaRows(t *testing.T) {
	t.Parallel()

	withMainRef := func(cfg Root, ref string) Root {
		cfg.Agents.Definitions["main"] = AgentDefinition{DefaultModel: ref}
		return cfg
	}
	withExploreRef := func(cfg Root, ref string) Root {
		cfg.Agents.SubagentModels["explore"] = SubagentConfig{Model: ref}
		return cfg
	}
	labelTwin := func(spentFirst bool) Root {
		cfg := noQuotaDefaultFixture()
		// Two rows one label names: the same provider/model on two
		// endpoints — one shared identity would collapse to a single row
		// before the view ever forms (ConfiguredLLMs de-duplicates), and
		// only rows that differ somewhere can both carry the label.
		cfg.LLMModels = []LLMModelConfig{
			{ID: "twin-1", Provider: "zcode-start-plan", Model: "GLM-x", BaseURL: "https://zcode-one.test", NoQuota: spentFirst},
			{ID: "twin-2", Provider: "zcode-start-plan", Model: "GLM-x", BaseURL: "https://zcode-two.test", NoQuota: !spentFirst},
		}
		return withMainRef(cfg, "zcode-start-plan/glm-x")
	}

	cases := []struct {
		name   string
		agent  string
		root   Root
		wantID string
	}{
		// (a) main's own reference names the spent row: undecided, so the
		// next choice — here the fallback — takes the row that can run.
		{"main's reference to a spent row", "main", withMainRef(markSpent(noQuotaDefaultFixture(), "llm-2"), "llm-2"), "llm-1"},
		{"another agent inherits past main's spent reference", "worker", withMainRef(markSpent(noQuotaDefaultFixture(), "llm-2"), "llm-2"), "llm-1"},
		// (b) the built-in type's own row is spent; main's choice stands.
		{"explore's spent row falls to main's choice", "explore",
			withExploreRef(withMainRef(markSpent(noQuotaDefaultFixture(), "llm-2"), "llm-1"), "llm-2"), "llm-1"},
		// (c) both references spent: the fallback takes the first usable row.
		{"explore's and main's references both spent", "explore",
			withExploreRef(withMainRef(markSpent(noQuotaDefaultFixture(), "llm-2", "llm-3"), "llm-2"), "llm-3"), "llm-1"},
		// (d) a label naming two rows takes the first with quota, whichever
		// order creation put them in.
		{"label: the first twin is spent", "main", labelTwin(true), "twin-2"},
		{"label: the second twin is spent", "main", labelTwin(false), "twin-1"},
		// (e) a label only a spent row carries: undecided, the fallback runs.
		{"label naming only a spent row", "main", withMainRef(markSpent(noQuotaDefaultFixture(), "llm-2"), "anthropic/claude-a"), "llm-1"},
		// (f) every row spent: the view's first row, never nil.
		{"every row spent", "main", withMainRef(markSpent(noQuotaDefaultFixture(), "llm-1", "llm-2", "llm-3"), "llm-2"), "llm-1"},
		// (g) no mark anywhere: the stored reference answers, as before.
		{"no spent rows keep the reference", "main", withMainRef(noQuotaDefaultFixture(), "llm-2"), "llm-2"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := EffectiveDefaultLLMFor(&c.root, c.agent)
			if got == nil {
				t.Fatalf("EffectiveDefaultLLMFor(%s) = nil, want row %s", c.agent, c.wantID)
			}
			if got.ID != c.wantID {
				t.Fatalf("EffectiveDefaultLLMFor(%s) = %s (%+v), want %s", c.agent, got.ID, got, c.wantID)
			}
		})
	}

	// The all-spent fallback is the first row's entry as it stands — mark
	// carried — so the round's request reaches the row and the 402 answer
	// it gets names the quota, not a missing model.
	allSpent := markSpent(noQuotaDefaultFixture(), "llm-1", "llm-2", "llm-3")
	got := EffectiveDefaultLLMFor(&allSpent, "main")
	if got == nil || got.ID != "llm-1" || !got.NoQuota {
		t.Fatalf("all-spent fallback = %+v, want the first row with its mark", got)
	}
}

// TestResolveModelRefStillResolvesSpentRows pins the half of plan 504 that
// must not move: ResolveModelRef is the explicit reference's check-and-pin,
// and the mark does not answer it — by id or by label, a stored reference
// still names its row while the row waits for quota.
func TestResolveModelRefStillResolvesSpentRows(t *testing.T) {
	t.Parallel()
	cfg := markSpent(noQuotaDefaultFixture(), "llm-2")

	// By id: the one row the reference names.
	entry, ok := ResolveModelRef(&cfg, "worker", "llm-2")
	if !ok || entry.ID != "llm-2" {
		t.Fatalf("ResolveModelRef(id of a spent row) = (%+v, %v), want llm-2, true", entry, ok)
	}
	if !entry.NoQuota {
		t.Fatalf("ResolveModelRef(id of a spent row) lost the mark: %+v", entry)
	}
	// By label: the first match, spent or not.
	if entry, ok = ResolveModelRef(&cfg, "worker", "Anthropic/Claude-A"); !ok || entry.ID != "llm-2" {
		t.Fatalf("ResolveModelRef(label of a spent row) = (%+v, %v), want llm-2, true", entry, ok)
	}
}

// TestSpentDefaultRefWarnsNothing pins the silence plan 504 asks for: a
// reference a spent row satisfies is not a dangling one — the warn-once
// registry must stay empty for it on both paths — while a reference nothing
// resolves still registers, in the same call shape.
func TestSpentDefaultRefWarnsNothing(t *testing.T) {
	t.Parallel()
	cfg := markSpent(noQuotaDefaultFixture(), "llm-2")

	// The definition path: spent reference, no registration.
	cfg.Agents.Definitions["warn-def"] = AgentDefinition{DefaultModel: "llm-2"}
	if got := EffectiveDefaultLLMFor(&cfg, "warn-def"); got == nil || got.ID != "llm-1" {
		t.Fatalf("spent reference = %+v, want the fallback llm-1", got)
	}
	if _, loaded := danglingModelRefWarned.Load("warn-def\x00llm-2"); loaded {
		t.Fatal("a reference to a spent row registered the dangling warning")
	}

	// The subagent-type path: same rule, and with main's own reference
	// spent too the answer is the fallback.
	cfg.Agents.SubagentModels["warn-sub"] = SubagentConfig{Model: "llm-2"}
	if got := EffectiveDefaultLLMFor(&cfg, "warn-sub"); got == nil || got.ID != "llm-1" {
		t.Fatalf("spent subagent row = %+v, want the fallback llm-1", got)
	}
	if _, loaded := danglingModelRefWarned.Load("warn-sub\x00llm-2"); loaded {
		t.Fatal("a spent subagent row registered the dangling warning")
	}

	// Contrast, the definition path again: a reference nothing resolves.
	cfg.Agents.Definitions["warn-def"] = AgentDefinition{DefaultModel: "llm-gone-warn-check"}
	if got := EffectiveDefaultLLMFor(&cfg, "warn-def"); got == nil || got.ID != "llm-1" {
		t.Fatalf("dangling reference = %+v, want the fallback llm-1", got)
	}
	if _, loaded := danglingModelRefWarned.Load("warn-def\x00llm-gone-warn-check"); !loaded {
		t.Fatal("a dangling reference did not register the warning")
	}
}

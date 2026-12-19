package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// The provider page offers every mainstream provider reached with a key, plus —
// from the subscription registry, not from this list — the two sign-ins.
func TestSupportedProvidersMatchMainstreamSet(t *testing.T) {
	want := []string{
		"openai",
		"anthropic",
		"alibaba",
		"google",
		"deepseek",
		"xai",
		"mistral",
		"moonshotai",
		"zhipuai",
		"minimax",
		// Owner 2026-11-07: Meituan LongCat, Tencent Cloud TokenHub,
		// Volcengine Ark and BytePlus ModelArk are offered by every surface.
		"meituan",
		"tencent",
		// Owner 2026-12-02/03 (plan 434): Baidu Qianfan and StepFun, in the
		// registry's own order — after Tencent, before Ark.
		"qianfan",
		"stepfun",
		"volcengine",
		"byteplus",
	}
	got := SupportedProviders()
	if len(got) != len(want) {
		t.Fatalf("providers = %#v, want %#v", got, want)
	}
	var signIns []string
	for _, sub := range subscription.Registry() {
		signIns = append(signIns, sub.ID())
	}
	if !reflect.DeepEqual(signIns, []string{
		"chatgpt", "opencode-go", "volcengine",
		"minimax-mcode", "minimax-mcode-cn", "minimax-mplan", "minimax-mplan-cn",
	}) {
		t.Fatalf("sign-ins = %#v, want the registry's seven", signIns)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("providers = %#v, want %#v", got, want)
		}
	}
	for _, provider := range got {
		switch provider {
		case "gemini", "cohere", "nous", "anthropic-custom":
			t.Fatalf("unexpected provider alias exposed: %s", provider)
		}
	}
}

func TestPromptMainLLMSetupQwenMethodsUseDistinctEndpoints(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		wantURL string
	}{
		{
			name:    "standard cn",
			method:  "Standard China — dashscope.aliyuncs.com",
			wantURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
		},
		{
			name:    "coding global",
			method:  "Coding Plan Global — coding-intl.dashscope.aliyuncs.com",
			wantURL: "https://coding-intl.dashscope.aliyuncs.com/v1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useSetupTestCatalog(t)
			selector := &fakeSelector{
				selects:  []string{"Qwen Cloud", tt.method, "qwen3.5-plus"},
				inputs:   []string{"sk-qwen", "", "", ""},
				confirms: []bool{false}, // no connection test
			}
			opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
			if err != nil {
				t.Fatalf("PromptMainLLMSetup error: %v", err)
			}
			if !ok {
				t.Fatal("PromptMainLLMSetup ok = false")
			}
			if opts.Provider != "alibaba" {
				t.Fatalf("provider = %q", opts.Provider)
			}
			if opts.BaseURL != tt.wantURL {
				t.Fatalf("base_url = %q, want %q", opts.BaseURL, tt.wantURL)
			}
		})
	}
}

func TestPromptMainLLMSetupGoogleUsesCanonicalProviderID(t *testing.T) {
	useSetupTestCatalog(t)
	selector := &fakeSelector{
		selects:  []string{"Google", "gemini-3.1-pro-preview"},
		inputs:   []string{"sk-google", "", "", ""},
		confirms: []bool{false}, // no connection test
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil {
		t.Fatalf("PromptMainLLMSetup error: %v", err)
	}
	if !ok {
		t.Fatal("PromptMainLLMSetup ok = false")
	}
	if opts.Provider != "google" {
		t.Fatalf("provider = %q", opts.Provider)
	}
	if opts.BaseURL != "https://generativelanguage.googleapis.com/v1beta/openai" {
		t.Fatalf("base_url = %q", opts.BaseURL)
	}
}

// Choosing the sign-in row on the first page signs in through the registry and
// saves the model the plan unlocked — no api_key anywhere in it, because the
// login is the credential.
func TestPromptMainLLMSetupChatGPTUsesOAuthWithoutAPIKey(t *testing.T) {
	sub := chatGPTLike()
	withSubscriptions(t, sub)
	opened := browserMachine(t)
	selector := &fakeSelector{
		selects:  []string{"ChatGPT", "gpt-future", subagentsNo},
		confirms: []bool{true},
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil {
		t.Fatal(err)
	}
	if !ok || sub.startCalls != 1 || len(*opened) != 1 {
		t.Fatalf("ok=%t sign-ins=%d opened=%v", ok, sub.startCalls, *opened)
	}
	if opts.Provider != "chatgpt" || opts.APIKey != "" || opts.BaseURL != openai.CodexBaseURL || opts.APIPath != "/responses" {
		t.Fatalf("options = %+v", opts)
	}
	if opts.Model != "gpt-future" {
		t.Fatalf("model = %q, want the plan's default row", opts.Model)
	}
}

// Declining the sign-in stops the setup before anything starts: no browser, no
// flow, nothing saved.
func TestPromptMainLLMSetupChatGPTRequiresExplicitLoginOptIn(t *testing.T) {
	sub := chatGPTLike()
	withSubscriptions(t, sub)
	opened := browserMachine(t)
	selector := &fakeSelector{
		selects:  []string{"ChatGPT"},
		confirms: []bool{false},
	}
	_, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil {
		t.Fatalf("PromptMainLLMSetup error: %v", err)
	}
	if ok {
		t.Fatal("expected setup to abort when the sign-in is declined")
	}
	if sub.startCalls != 0 || len(*opened) != 0 {
		t.Fatalf("sign-ins=%d opened=%v, want nothing started", sub.startCalls, *opened)
	}
}

func TestPromptMainLLMSetupMiniMaxUsesAnthropicEndpoint(t *testing.T) {
	useSetupTestCatalog(t)
	selector := &fakeSelector{
		selects:  []string{"MiniMax", "MiniMax API key (Global) — api.minimax.io", "MiniMax-M2.7"},
		inputs:   []string{"sk-minimax", "", ""},
		confirms: []bool{false}, // no connection test
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil {
		t.Fatalf("PromptMainLLMSetup error: %v", err)
	}
	if !ok {
		t.Fatal("PromptMainLLMSetup ok = false")
	}
	if opts.Provider != "minimax" {
		t.Fatalf("provider = %q", opts.Provider)
	}
	// No trailing slash: one normalized endpoint per provider, the same rule
	// the row's identity follows (plan 259/260). The path is the endpoint's own
	// protocol, so the Messages client appends "/v1/messages" under it.
	if opts.BaseURL != "https://api.minimax.io/anthropic" {
		t.Fatalf("base_url = %q", opts.BaseURL)
	}
	if opts.APIPath != appcfg.APIPathAnthropicMessages {
		t.Fatalf("api_path = %q, want %q", opts.APIPath, appcfg.APIPathAnthropicMessages)
	}
}

func TestPromptMainLLMSetupPersistsReasoningEffort(t *testing.T) {
	useSetupTestCatalog(t)
	selector := &fakeSelector{
		selects:  []string{"Anthropic", "claude-sonnet-4-6", "high", subagentsYes},
		inputs:   []string{"sk-test", "https://api.anthropic.com", ""},
		confirms: []bool{false}, // no connection test
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil || !ok {
		t.Fatalf("PromptMainLLMSetup ok=%t err=%v", ok, err)
	}
	// The level is the model row's default (plan 311), not a param entry: the
	// save writes cap_default_effort and drops any effort the params pinned.
	if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "high" {
		t.Fatalf("cap default = %v, want high", opts.CapDefaultEffort)
	}
	if opts.UpdateParams || opts.ParamsJSON != "" {
		t.Fatalf("params = %q (update=%t), want the save to write none", opts.ParamsJSON, opts.UpdateParams)
	}
	found := false
	for _, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Default reasoning effort\nChoose the default for anthropic/claude-sonnet-4-6.") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a default reasoning effort page, got %#v", selector.selectLabels)
	}
	// /connect walks the same authorization page as onboarding, after the
	// model and before the review, and its answer rides the saved options.
	subagentPage := false
	for _, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Subagents\n") {
			subagentPage = true
		}
	}
	if !subagentPage {
		t.Fatalf("expected the subagent authorization page, got %#v", selector.selectLabels)
	}
	if !opts.SubagentAllowed {
		t.Fatalf("opts.SubagentAllowed = false, want the page's yes")
	}
}

// The level page is mandatory for a model that has levels (owner 2026-12-03:
// 默认思考档位改成必选): Esc there is the step back a page, so it records no level
// and writes none — the flow never moves forward with an unanswered level.
func TestPromptMainLLMSetupEffortPageEscAnswersNothing(t *testing.T) {
	useSetupTestCatalog(t)
	cfg := setupTestConfig(t, &fakeSelector{})
	selector := &effortBackSelector{fakeSelector: *cfg.Selector.(*fakeSelector), backAt: map[string]int{"Default reasoning effort": 1}}
	cfg.Selector = selector
	setup := apiKeyEffortSetup(cfg, "anthropic", "claude-sonnet-4-6", "https://api.anthropic.com")
	defer setup.closeState()

	ok, err := setup.promptDefaultEffort()
	if err != nil || ok {
		t.Fatalf("promptDefaultEffort ok=%t err=%v, want the Esc the page reports as no answer", ok, err)
	}
	if setup.defaultEffort != "" || setup.effortAnswered {
		t.Fatalf("answer = %q answered=%t, want nothing recorded", setup.defaultEffort, setup.effortAnswered)
	}
}

func TestPromptMainLLMSetupKeepsOtherParamsWhenSettingEffort(t *testing.T) {
	useSetupTestCatalog(t)
	selector := &fakeSelector{
		selects:  []string{"Anthropic", "claude-sonnet-4-6", "low"},
		inputs:   []string{"sk-test", "https://api.anthropic.com", ""},
		confirms: []bool{false, true}, // no connection test; the row exists, so the save asks before replacing it
	}
	cfg := setupTestConfig(t, selector)
	// The row already carries request parameters and an effort: the save keeps
	// the one and replaces the other with the row's default (plan 311).
	params := `{"temperature":0.2,"reasoning":{"effort":"high"}}`
	seedEffortRow(t, cfg, process.LLMModelInput{
		Provider: "anthropic", Model: "claude-sonnet-4-6", BaseURL: "https://api.anthropic.com",
		APIKey: strPtrTUI("sk-old"), ParamsJSON: &params,
	})
	opts, ok, err := PromptMainLLMSetup(cfg)
	if err != nil || !ok {
		t.Fatalf("PromptMainLLMSetup ok=%t err=%v", ok, err)
	}
	if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "low" {
		t.Fatalf("cap default = %v, want low", opts.CapDefaultEffort)
	}
	rep, err := process.Execute(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}, opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	row := readRow(t, cfg, rep.ModelID)
	if !strings.Contains(row.ParamsJSON, `"temperature":0.2`) {
		t.Fatalf("params = %q, want the other request fields kept", row.ParamsJSON)
	}
	if strings.Contains(row.ParamsJSON, `"effort"`) {
		t.Fatalf("params = %q, want the stored effort removed", row.ParamsJSON)
	}
	if row.CapDefaultEffort != "low" {
		t.Fatalf("cap_default_effort = %q, want low", row.CapDefaultEffort)
	}
}

type wizardSelector struct {
	selects       []string
	inputs        []string
	confirms      []bool
	inputLabels   []string
	inputDefaults []string
	si            int
	ii            int
	ci            int
}

func (f *wizardSelector) Select(string, []string, string) (string, bool, error) {
	if f.si >= len(f.selects) {
		return "", false, nil
	}
	v := f.selects[f.si]
	f.si++
	return v, true, nil
}

func (f *wizardSelector) MultiSelect(_ string, _ []string, defaults []string) ([]string, bool, error) {
	return defaults, true, nil
}

func (f *wizardSelector) Input(label string, defaultValue string) (string, bool, error) {
	f.inputLabels = append(f.inputLabels, label)
	f.inputDefaults = append(f.inputDefaults, defaultValue)
	if f.ii >= len(f.inputs) {
		return "", false, nil
	}
	v := f.inputs[f.ii]
	f.ii++
	return v, true, nil
}

func (f *wizardSelector) Confirm(string, bool) (bool, bool, error) {
	if f.ci >= len(f.confirms) {
		return false, false, nil
	}
	v := f.confirms[f.ci]
	f.ci++
	return v, true, nil
}

func (f *wizardSelector) SelectRich(_ string, items []SelectItem, _ int) (int, bool, error) {
	if f.si >= len(f.selects) {
		return -1, false, nil
	}
	v := f.selects[f.si]
	f.si++
	return scriptedItem(items, v)
}

func (f *wizardSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return f.Input(label, defaultValue)
}

// Review saves unless the script runs out of answers before it: a wizard run
// that scripts nothing is one the user closes.
func (f *wizardSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	if f.si >= len(f.selects) && f.ii >= len(f.inputs) {
		return -1, false, nil
	}
	return 0, true, nil
}

// composedConfigForTest reads the configuration the runtime would run on: the
// file's startup sections plus the database's runtime sections (plan 187). A
// setup or /connect write goes to the database (plan 188 W9), so a test that
// read the file would see an empty agents section after it.
func composedConfigForTest(t *testing.T, home string) appcfg.Root {
	t.Helper()
	cfg, ok, err := process.ComposedStartupConfig(context.Background(), home)
	if err != nil {
		t.Fatalf("compose config: %v", err)
	}
	if !ok {
		t.Fatalf("no composed configuration for %s", home)
	}
	return cfg
}

func TestOnboardPickModelListsTheProvidersModels(t *testing.T) {
	useSetupTestCatalog(t)
	calls := stubProviderModels(t, []string{"gpt-5.5", "gpt-5.5-mini"}, nil)
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("FOREBRAIN_HOME", home)

	var out strings.Builder
	w := &Wizard{
		rt: process.Context{
			Home:       home,
			ConfigPath: cfgPath,
			Config:     appcfg.Root{},
		},
		out: &out,
		selector: &wizardSelector{
			// The picker's second id and the authorization page — the pages
			// onboarding asks. This model is in no catalog and names no level,
			// so the level page is skipped (owner 2026-12-03).
			selects: []string{"OpenAI", "gpt-5.5-mini", subagentsNo},
			inputs:  []string{"sk-onboard", "https://api.openai.com/v1"},
			// The connection test is asked for every model reached with a key.
			confirms: []bool{false},
		},
	}
	if err := w.run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("list calls = %d, want one (onboarding asks the provider like /connect)", len(*calls))
	}
	asked := (*calls)[0]
	if asked.Provider != "openai" {
		t.Fatalf("list provider = %q, want openai", asked.Provider)
	}
	if asked.APIKey == nil || *asked.APIKey != "sk-onboard" {
		t.Fatalf("list key = %v, want the key the onboarding page took", asked.APIKey)
	}
	db, err := process.StateDB(process.Context{Home: home, ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	defer db.Close()
	row, found, err := (&state.LLMModelStore{DB: db}).FindByIdentity(context.Background(),
		"openai", "gpt-5.5-mini", "https://api.openai.com/v1", appcfg.APIPathChatCompletions)
	if err != nil || !found {
		t.Fatalf("find the row: found=%t err=%v", found, err)
	}
	if row.Model != "gpt-5.5-mini" {
		t.Fatalf("row model = %q", row.Model)
	}
	w.printSummary(&out)
	if got := stripANSI(out.String()); !strings.Contains(got, "Model:  openai/gpt-5.5-mini") {
		t.Fatalf("expected the picker's model in the summary, got %q", got)
	}
}

func TestOnboardConfiguresLLMWhenMissing(t *testing.T) {
	useSetupTestCatalog(t)
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("FOREBRAIN_HOME", home)

	var out strings.Builder
	w := &Wizard{
		rt: process.Context{
			Home:       home,
			ConfigPath: cfgPath,
			Config:     appcfg.Root{},
		},
		out: &out,
		selector: &wizardSelector{
			selects: []string{
				"OpenAI",
				"gpt-5.5",
				// The model's default thinking level (plan 311): the page names
				// the levels the way every picker does.
				"high",
				// The subagent authorization page (283): onboarding asks it
				// like /connect does, and the answer reaches the row.
				subagentsYes,
			},
			inputs: []string{
				"sk-live-secret",
				"https://api.openai.com/v1",
				"",
				"",
				"",
				"",
				"",
			},
			confirms: []bool{false}, // no connection test
		},
	}
	if err := w.run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	loaded := composedConfigForTest(t, home)
	v := appcfg.ValidateMainAgentLLMConfigured(&loaded)
	if !v.Complete() {
		t.Fatalf("expected LLM configured, missing=%v", v.MissingFields())
	}
	// The authorization page's answer is the row's switch, not a display value.
	db, err := process.StateDB(process.Context{Home: home, ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	defer db.Close()
	row, found, err := (&state.LLMModelStore{DB: db}).FindByIdentity(context.Background(),
		"openai", "gpt-5.5", "https://api.openai.com/v1", appcfg.APIPathChatCompletions)
	if err != nil || !found {
		t.Fatalf("find the row: found=%t err=%v", found, err)
	}
	if !row.SubagentAllowed {
		t.Fatalf("row.SubagentAllowed = false, want the page's yes")
	}
	w.printSummary(&out)
	if got := stripANSI(out.String()); !strings.Contains(got, "Model:  openai/gpt-5.5") {
		t.Fatalf("expected configured LLM summary, got %q", got)
	}
}

// configuredMainLLMTestConfig is a configuration whose main agent already runs
// on a model — the shape a stored model table and its default_model leave in
// the loaded root.
func configuredMainLLMTestConfig(t *testing.T) appcfg.Root {
	t.Helper()
	params, err := appcfg.ParseLLMRequestParamsJSON("")
	if err != nil {
		t.Fatalf("parse params: %v", err)
	}
	entry := appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5.5",
		APIKey:   "${OPENAI_API_KEY}",
		BaseURL:  "https://api.openai.com/v1",
	}
	if len(params) > 0 {
		entry.Params = params
	}
	return appcfg.Root{LLMModels: modelRowsForTest(entry), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
}

func TestOnboardShowsConfiguredLLMAsDone(t *testing.T) {
	var out strings.Builder
	home := t.TempDir()
	cfg := configuredMainLLMTestConfig(t)
	w := &Wizard{
		rt: process.Context{
			Home:       home,
			ConfigPath: filepath.Join(home, "forebrain.yaml"),
			Config:     cfg,
		},
		out: &out,
		selector: &wizardSelector{
			selects: []string{},
			inputs:  []string{"", "", ""},
		},
	}
	if err := w.run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	w.printSummary(&out)
	if got := stripANSI(out.String()); !strings.Contains(got, "Model:  openai/gpt-5.5") {
		t.Fatalf("expected configured LLM summary, got %q", got)
	}
}

func TestSelectLLMProviderUsesSelectorLabels(t *testing.T) {
	useSetupTestCatalog(t)
	home := t.TempDir()
	choice, ok, err := PromptMainLLMSetup(PromptConfig{
		Selector: &wizardSelector{
			// provider, model, the default level, then the authorization (283)
			selects: []string{"Anthropic", "claude-sonnet-4-6", "high", subagentsNo},
			inputs:  []string{"sk-test", "https://api.anthropic.com", ""},
			confirms: []bool{
				false, // no connection test
			},
		},
		Home:       home,
		ConfigPath: filepath.Join(home, "forebrain.yaml"),
	})
	if err != nil {
		t.Fatalf("PromptMainLLMSetup error: %v", err)
	}
	if !ok {
		t.Fatal("expected provider selection")
	}
	if choice.Provider != "anthropic" {
		t.Fatalf("provider = %q", choice.Provider)
	}
	if choice.BaseURL != "https://api.anthropic.com" {
		t.Fatalf("base_url = %q", choice.BaseURL)
	}
}

// Esc on the first page of the model setup closes the onboarding: there is
// nothing to go back to, and no model to continue with.
func TestOnboardReturnsErrCancelledWhenStepCancelled(t *testing.T) {
	home := t.TempDir()
	w := &Wizard{
		rt: process.Context{
			Home:       home,
			ConfigPath: filepath.Join(home, "forebrain.yaml"),
			Config:     appcfg.Root{},
		},
		selector: &wizardSelector{},
	}
	if err := w.run(context.Background()); !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected ErrCancelled, got %v", err)
	}
}

// Esc walks back through the pages: from the review to the model, where the
// model chosen before is still the default, and from the channels to the
// review, which saves again.
func TestOnboardEscGoesBackAPage(t *testing.T) {
	useSetupTestCatalog(t)
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("FOREBRAIN_HOME", home)
	// Esc on the supported-inputs page is the step back this test drives: it
	// lands on the level, which is asked again and opens on what was chosen
	// before; Esc on the connection question lands back on the inputs.
	selector := &backtrackSelector{fakeSelector: fakeSelector{
		selects:  []string{"OpenAI", "gpt-5.5", "high", "low", subagentsNo},
		inputs:   []string{"sk-live-secret"},
		confirms: []bool{false, false}, // no connection test, on either pass
	}, backAt: map[string]int{"Supported inputs": 1, "Test connection?": 1}}
	w := &Wizard{rt: process.Context{Home: home, ConfigPath: cfgPath}, out: io.Discard, selector: selector}
	if err := w.run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if got := strings.Join(selector.pages, " → "); got != "Welcome to Forebrain Harness → OpenAI API key → Model → Default reasoning effort → Supported inputs → Default reasoning effort → Supported inputs → Test connection? → Supported inputs → Test connection? → Subagents → Review" {
		t.Fatalf("pages = %s", got)
	}
	// Esc on the inputs lands on the level before it, and the page opens on the
	// level answered there before.
	if got := selector.selectDefaults[3]; got != "high" {
		t.Fatalf("effort default on the way back = %q, want the level chosen before", got)
	}
	loaded := composedConfigForTest(t, home)
	// The configured model is one row of the model table (plan 262), and the
	// effort the wizard picked travels in its params.
	entry := appcfg.EffectiveDefaultLLMFor(&loaded, "main")
	if entry == nil {
		t.Fatal("the configured model does not resolve")
	}
	if params := fmt.Sprintf("%s", entry.Params); !strings.Contains(params, `"effort":"low"`) {
		t.Fatalf("params = %s, want the effort chosen on the second pass", params)
	}
}

// Back on the providers, the picker opens on the provider picked before —
// and on the plan picked before, for a provider offered by plan.
func TestSetupBackOnProvidersOpensOnTheChoiceMade(t *testing.T) {
	useSetupTestCatalog(t)
	for _, tc := range []struct {
		name    string
		selects []string
		want    []string
	}{
		{"single way in", []string{"OpenAI", "OpenAI"}, []string{"", "OpenAI"}},
		{"by plan", []string{"Qwen Cloud", "Coding Plan Global", "Qwen Cloud", "Coding Plan Global"},
			[]string{"", "", "Qwen Cloud", "Coding Plan Global"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			title := "OpenAI API key"
			if strings.HasPrefix(tc.name, "by plan") {
				title = "Qwen API key"
			}
			selector := &backtrackSelector{fakeSelector: fakeSelector{selects: tc.selects, inputs: []string{"sk-test"}, confirms: []bool{false}}, backAt: map[string]int{title: 1}}
			if _, _, err := PromptMainLLMSetup(setupTestConfig(t, selector)); err != nil {
				t.Fatalf("setup: %v", err)
			}
			if got := selector.selectDefaults[:len(tc.want)]; strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("pickers opened on %q, want %q", got, tc.want)
			}
		})
	}
}

var _ Selector = (*wizardSelector)(nil)

// TestCharacterizationSlashReloadKeepsEnvironmentConfigLive pins the invariant
// that the Environment's config is the live one after a configuration is
// applied, not just the session's own copy.
//
// The session owns no copy: the environment is the single owner of the live
// configuration, and an application publishes it there (Environment.Deps). This
// is load-bearing rather than tidy: Environment.stateRoot() resolves the
// active primary agent's workspace from Env.Config, and the run executor calls
// AgentContextForProject with it after the TUI has already built a context
// from its own copy. The executor's value therefore wins, so a stale Env.Config
// would silently send the agent's plan-path and session-mode lookups at the
// previous agent's workspace.
func TestCharacterizationConfigApplyKeepsEnvironmentConfigLive(t *testing.T) {
	reply := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	s := newCharacterizationSession(t, &steerInjectingLLM{results: []*llm.Result{{Message: &reply}}})

	t.Setenv("FOREBRAIN_CHARACTERIZATION_TEST_KEY", "test-key")
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_CHARACTERIZATION_TEST_KEY}"
	cfgPath := filepath.Join(s.home(), "forebrain.yaml")
	if err := appcfg.Save(cfgPath, *s.cfg()); err != nil {
		t.Fatalf("appcfg.Save (initial): %v", err)
	}

	updated := *s.cfg()
	// The applied change is a file-carried setting: the model table is state
	// and cannot be what the file changes (plan 315).
	updated.ApprovalPreset = appcfg.ApprovalPresetFullAccess
	if err := appcfg.Save(cfgPath, updated); err != nil {
		t.Fatalf("appcfg.Save (updated): %v", err)
	}

	if err := seedConfigFromFile(s); err != nil {
		t.Fatalf("seedConfigFromFile = %v, want nil", err)
	}

	if got := s.cfg().ApprovalPreset; got != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("session config approval preset = %q, want the applied value", got)
	}
	if s.Env == nil || s.Env.Deps.Config() == nil {
		t.Fatal("characterization session must carry an Environment with a config")
	}
	if got := s.Env.Deps.Config().ApprovalPreset; got != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("Environment config approval preset = %q, want %q: applying a configuration must leave "+
			"the Environment holding the live config, because the run executor resolves the "+
			"agent state root from it", got, appcfg.ApprovalPresetFullAccess)
	}
}

// TestCharacterizationConfigApplyKeepsTheSessionPermissionPreset pins that a
// preset chosen with /permissions survives an application of the
// configuration.
//
// The choice is never written to forebrain.yaml; it lives in the permission
// store, scoped to the session, so the environment's application — which
// cannot see session state — has nothing to undo. Changing the configuration
// for any unrelated reason must not silently revert the user's sandbox
// choice, and the choice must not leak into the applied config either.
func TestCharacterizationConfigApplyKeepsTheSessionPermissionPreset(t *testing.T) {
	reply := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	s := newCharacterizationSession(t, &steerInjectingLLM{results: []*llm.Result{{Message: &reply}}})

	t.Setenv("FOREBRAIN_CHARACTERIZATION_TEST_KEY", "test-key")
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_CHARACTERIZATION_TEST_KEY}"
	// The file on disk asks for a writable workspace.
	s.cfg().SandboxMode = appcfg.SandboxModeWorkspaceWrite
	cfgPath := filepath.Join(s.home(), "forebrain.yaml")
	if err := appcfg.Save(cfgPath, *s.cfg()); err != nil {
		t.Fatalf("appcfg.Save: %v", err)
	}

	// The user then picks the wider preset for this session only.
	if _, err := s.ApplyPermissionPreset("char-preset", string(safety.PresetFullAccess)); err != nil {
		t.Fatalf("ApplyPermissionPreset: %v", err)
	}
	sessionSandbox := func() appcfg.SandboxMode {
		return safety.ConfigForSnapshot(s.cfg(), s.runner().PermissionSnapshotForSession("char-preset")).SandboxMode
	}
	if got := sessionSandbox(); got != appcfg.SandboxModeDangerFullAccess {
		t.Fatalf("session sandbox after preset = %q, want %q", got, appcfg.SandboxModeDangerFullAccess)
	}

	// Applying the same unchanged configuration must not undo that.
	if err := seedConfigFromFile(s); err != nil {
		t.Fatalf("seedConfigFromFile: %v", err)
	}
	if got := sessionSandbox(); got != appcfg.SandboxModeDangerFullAccess {
		t.Fatalf("session sandbox after the application = %q, want the session preset %q to survive: "+
			"applying the configuration must not silently restore the sandbox the user moved away from",
			got, appcfg.SandboxModeDangerFullAccess)
	}
	// The file carries no approval setting of its own, so its derived sandbox
	// is read-only (this launch project is undecided) and the session's own
	// danger-full-access must not have moved it.
	if got := s.cfg().SandboxMode; got != appcfg.SandboxModeReadOnly {
		t.Fatalf("live config sandbox = %q, want the file's derived %q: a session preset must not move the config other conversations run under",
			got, appcfg.SandboxModeReadOnly)
	}
}

// TestCharacterizationConfigApplyLetsYOLOOutrankTheSessionPreset pins the other
// half of the rule above: a session-scoped preset may not walk back YOLO.
//
// YOLO comes from the environment, not from anything the user picked in this
// session, so the session's own sandbox choice gives way to it.
func TestCharacterizationConfigApplyLetsYOLOOutrankTheSessionPreset(t *testing.T) {
	reply := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	s := newCharacterizationSession(t, &steerInjectingLLM{results: []*llm.Result{{Message: &reply}}})

	t.Setenv("FOREBRAIN_CHARACTERIZATION_TEST_KEY", "test-key")
	s.cfg().LLMModels[0].APIKey = "${FOREBRAIN_CHARACTERIZATION_TEST_KEY}"
	s.cfg().SandboxMode = appcfg.SandboxModeWorkspaceWrite
	if err := appcfg.Save(filepath.Join(s.home(), "forebrain.yaml"), *s.cfg()); err != nil {
		t.Fatalf("appcfg.Save: %v", err)
	}
	if _, err := s.ApplyPermissionPreset("char-preset-yolo", string(safety.PresetWorkspaceWrite)); err != nil {
		t.Fatalf("ApplyPermissionPreset: %v", err)
	}

	t.Setenv(safety.EnvYOLO, "1")
	if err := seedConfigFromFile(s); err != nil {
		t.Fatalf("seedConfigFromFile: %v", err)
	}
	snap := s.runner().PermissionSnapshotForSession("char-preset-yolo")
	if got := safety.ConfigForSnapshot(s.cfg(), snap).SandboxMode; got != appcfg.SandboxModeDangerFullAccess {
		t.Fatalf("session sandbox under YOLO = %q, want %q: a session preset must not walk YOLO back",
			got, appcfg.SandboxModeDangerFullAccess)
	}
}

// TestConfigApplyRepointsEveryConfigHolder pins P2-8's invariant: the
// environment is the single owner of the live config, and applying a
// configuration swaps the pointer it holds rather than overwriting a value in
// place.
//
// Two things follow, and both used to be easy to get wrong. The session must
// read the new config without being told (it has no copy of its own any more),
// and every pointer the session handed out has to be re-pointed -- the user
// hook runtime captured &ChatSession.Config at construction and was never
// updated, which only worked while that field was a value whose contents were
// overwritten. Reading the config through the environment turns that silent
// aliasing into an explicit hand-off.
func TestConfigApplyRepointsEveryConfigHolder(t *testing.T) {
	t.Setenv("FOREBRAIN_REPOINT_TEST_KEY", "test-key")
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	path := filepath.Join(home, "forebrain.yaml")
	body := "agents:\n  definitions:\n    main:\n      primary: true\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	cfg, err := loadDocumentForTest(path)
	require.NoError(t, err)
	// The model table is state, not a file section (plan 315).
	cfg.LLMModels = modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-old",
		APIKey: "${FOREBRAIN_REPOINT_TEST_KEY}", BaseURL: "http://localhost:0/v1",
	})

	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main"}).WithConfig(&cfg)}
	require.NoError(t, runner.Load())
	s := sessionEnv{Home: home, Config: cfg, Runner: runner}.session()
	s.userHooks = &hook.Runtime{Home: home, Cfg: s.cfg()}

	before := s.cfg()
	// The applied change rides a file-carried setting: the model table is
	// state, so it cannot be what the file changes (plan 315).
	require.NoError(t, os.WriteFile(path, []byte(body+"approval_preset: full_access\n"), 0o600))
	require.NoError(t, seedConfigFromFile(s))

	require.NotSame(t, before, s.cfg(), "an application must publish a new config, not mutate the old one in place")
	require.Equal(t, appcfg.ApprovalPresetFullAccess, s.cfg().ApprovalPreset)
	require.Same(t, s.cfg(), s.Env.Deps.Config(),
		"the session must read the environment's config, not a copy of it")
	require.Same(t, s.cfg(), s.runner().Config(),
		"the runner shares the environment's Deps, so it sees the same config")
	require.Same(t, s.cfg(), s.userHooks.Cfg,
		"the user hook runtime holds a pointer the session handed out; an application must re-point it")
}

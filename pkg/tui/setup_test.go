package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/opencode"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestStartupConfigErrorReportsUnconfiguredModel(t *testing.T) {
	process.ResetResolve()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	cfg := "agents:\n  definitions:\n    main:\n      llm_providers:\n        - provider: openai\n          model: gpt-5\n          api_key: ${OPENAI_API_KEY}\n          base_url: https://api.openai.com/v1\n"
	if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := os.Stat(filepath.Join(home, ".env")); !os.IsNotExist(err) {
		t.Fatalf("expected missing .env, got err=%v", err)
	}
	needs, err := NeedsFirstSetup()
	if err != nil {
		t.Fatalf("NeedsFirstSetup: %v", err)
	}
	if !needs {
		// The ${OPENAI_API_KEY} reference expands to an empty key, so the
		// main agent LLM is not fully configured: first setup is not done.
		t.Fatal("NeedsFirstSetup = false for copied config whose env secret is missing, want true")
	}
	startupErr := StartupConfigError()
	if startupErr == nil {
		t.Fatal("StartupConfigError = nil, want diagnostic")
	}
	msg := startupErr.Error()
	if !strings.Contains(msg, "api_key") || !strings.Contains(msg, "Add a model with /connect") {
		t.Fatalf("diagnostic should name the missing field and where to add a model, got %q", msg)
	}
	if strings.Contains(msg, ".env") {
		t.Fatalf("diagnostic must not name a retired storage location, got %q", msg)
	}
}

// The startup config error names the effective default entry — and only it.
// The llm_providers fallback the sentence used to describe is retired with that
// config key (plan 315), so naming it told the reader to edit something the
// product no longer has; copy that outlives the feature it describes is the
// defect, not a follow-up (owner 2026-11-17).
func TestStartupConfigErrorNamesTheEffectiveDefaultEntryOnly(t *testing.T) {
	const cfgPath = "/home/someone/.forebrain/forebrain.yaml"
	msg := formatStartupConfigError("/home/someone", cfgPath, []string{"model", "api_key"})
	if !strings.Contains(msg, "set the missing fields (model, api_key)") {
		t.Fatalf("diagnostic must name the missing fields it was given, got %q", msg)
	}
	if !strings.Contains(msg, "on the effective default entry — agents.definitions.main.default_model's target — in "+cfgPath) {
		t.Fatalf("diagnostic must name the effective default entry and the config it lives in, got %q", msg)
	}
	if strings.Contains(msg, "llm_providers") {
		t.Fatalf("diagnostic names the retired llm_providers key, got %q", msg)
	}
	// The sentence is one clause with an em-dash aside; the middle dot the
	// product retired from its copy is not part of it either.
	if strings.Contains(msg, "·") {
		t.Fatalf("diagnostic carries a middle dot, got %q", msg)
	}
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

func MainAgentLLMMissingFields() ([]string, error) {
	rt, err := process.Resolve()
	if err != nil {
		return nil, err
	}
	return MainAgentLLMMissingFieldsWithConfig(rt.Config), nil
}

func MainAgentLLMConfigured() (bool, error) {
	rt, err := process.Resolve()
	if err != nil {
		return false, err
	}
	return MainAgentLLMConfiguredWithConfig(rt.Config), nil
}

// MainAgentLLMConfiguredWithConfig is the config-parameterised variant of
// MainAgentLLMConfigured that avoids an extra process.Resolve() call
// when the caller already has a loaded config.
func MainAgentLLMConfiguredWithConfig(cfg appcfg.Root) bool {
	return appcfg.ValidateMainAgentLLMConfigured(&cfg).Complete()
}

func TestMainAgentLLMConfiguredTrueWhenMainLLMFullyConfigured(t *testing.T) {
	process.ResetResolve()
	// The section validator is process-wide and a previous test may have left
	// one bound to its own home.
	state.SetSectionValidator(nil)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	cfg := "agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-main\n"
	cfgPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	// The model itself is a row of the table (plan 315): /connect stores it
	// there, and the completeness check reads it back from the composed
	// configuration.
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatalf("state dir: %v", err)
	}
	seedDB, err := state.OpenStateFromHome(context.Background(), home, "")
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	if _, err := (&state.LLMModelStore{DB: seedDB}).Create(context.Background(), state.LLMModel{
		ID: "llm-main", Provider: "openai", Model: "gpt-5",
		BaseURL: "https://api.openai.com/v1", APIPath: "/chat/completions", APIKey: "sk-test",
	}); err != nil {
		t.Fatalf("store the model row: %v", err)
	}
	// The definitions live in the database too (plan 187): the composed
	// configuration is what the check reads, and the row is what it resolves.
	if err := (&state.ConfigStore{DB: seedDB}).UpdateSection(context.Background(), "agents", func(json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"definitions":{"main":{"primary":true,"default_model":"llm-main"}}}`), nil
	}); err != nil {
		t.Fatalf("store the agents section: %v", err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatalf("close state: %v", err)
	}
	ok, err := MainAgentLLMConfigured()
	if err != nil {
		t.Fatalf("MainAgentLLMConfigured: %v", err)
	}
	if !ok {
		t.Fatal("MainAgentLLMConfigured = false, want true")
	}
	needs, err := NeedsFirstSetup()
	if err != nil {
		t.Fatalf("NeedsFirstSetup: %v", err)
	}
	if needs {
		t.Fatal("NeedsFirstSetup = true, want false")
	}
}

func TestMainAgentLLMConfiguredFalseWhenMainLLMFieldsMissing(t *testing.T) {
	process.ResetResolve()
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ok, err := MainAgentLLMConfigured()
	if err != nil {
		t.Fatalf("MainAgentLLMConfigured: %v", err)
	}
	if ok {
		t.Fatal("MainAgentLLMConfigured = true, want false")
	}
	missing, err := MainAgentLLMMissingFields()
	if err != nil {
		t.Fatalf("MainAgentLLMMissingFields: %v", err)
	}
	want := []string{"provider", "model", "api_key", "base_url"}
	if !reflect.DeepEqual(missing, want) {
		t.Fatalf("missing = %#v, want %#v", missing, want)
	}
	needs, err := NeedsFirstSetup()
	if err != nil {
		t.Fatalf("NeedsFirstSetup: %v", err)
	}
	if !needs {
		// An existing but incomplete config means first setup never finished;
		// a seeded skeleton and a hand-written partial config are the same
		// state to this predicate.
		t.Fatal("NeedsFirstSetup = false for existing incomplete config, want true")
	}
	if err := StartupConfigError(); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("StartupConfigError = %v, want api_key diagnostic", err)
	}
}

// TestNeedsFirstSetupTrueAfterHomeEnsureSeedsSkeleton is the regression test
// for the fresh-home launch dead end: the interactive launch resolves the
// runtime (project-MCP consent) before it checks for first setup, and that
// resolve seeds an incomplete forebrain.yaml skeleton into the new home. A
// file-existence predicate saw the skeleton and skipped onboarding forever;
// the predicate must still report first setup after the seed.
func TestNeedsFirstSetupTrueAfterHomeEnsureSeedsSkeleton(t *testing.T) {
	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	rt, err := process.Resolve()
	if err != nil {
		t.Fatalf("process.Resolve: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rt.Home, "forebrain.yaml")); err != nil {
		t.Fatalf("expected home.Ensure to seed the config skeleton: %v", err)
	}
	needs, err := NeedsFirstSetup()
	if err != nil {
		t.Fatalf("NeedsFirstSetup: %v", err)
	}
	if !needs {
		t.Fatal("NeedsFirstSetup = false for seeded skeleton config, want true")
	}
}

// TestNeedsFirstSetupReportsAnUnreachableDatabase pins plan 236 step 2 at the
// surface an operator actually sees: a home whose forebrain.yaml names a MySQL
// server this process cannot reach must report that failure, not read the file
// — which holds little more than the URL — and conclude that a configured
// install still has to be set up. The gateway reaches this same predicate
// through cmd/forebrain's gatewayNeedsFirstSetup, which is this function.
func TestNeedsFirstSetupReportsAnUnreachableDatabase(t *testing.T) {
	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	cfg := "gateway:\n  http_addr: 127.0.0.1:6060\ndatabase:\n  url: mysql://fb:s3cret-pw@127.0.0.1:1/forebrain\n"
	if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	needs, err := NeedsFirstSetup()
	if err == nil {
		t.Fatalf("NeedsFirstSetup = (%v, nil) for an unreachable database, want the error", needs)
	}
	if needs {
		t.Fatalf("NeedsFirstSetup = (true, %v), want (false, err)", err)
	}
	if cfgPath := filepath.Join(home, "forebrain.yaml"); !strings.Contains(err.Error(), cfgPath) {
		t.Fatalf("NeedsFirstSetup error %q does not name the config file %s", err, cfgPath)
	}
	if strings.Contains(err.Error(), "s3cret-pw") {
		t.Fatalf("NeedsFirstSetup error %q echoes the password", err)
	}
}

// useSetupTestCatalog pins the shared catalog to a small deterministic set so
// provider-option assertions do not depend on the embedded asset's ordering.
// The reasoning_options mirror each model's real shipped row: the levels a
// picker offers are catalog data now, so a fixture without them would describe
// a model with nothing to choose. Every entry carries its "id": an entry
// without one is not a catalog hit (llm.Hit.CatalogHit — the Web form has
// always worked this way, an empty catalog_id being a miss), and all 889
// entries of the shipped catalog carry one.
func useSetupTestCatalog(t *testing.T) {
	t.Helper()
	cat, err := llm.Parse([]byte(`{
		"anthropic/claude-sonnet-4-6": {"id": "anthropic/claude-sonnet-4-6", "name": "Claude Sonnet 4.6", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high", "max"]}, {"type": "budget_tokens", "min": 1024}],
			"limit": {"context": 200000, "output": 64000}},
		"anthropic/claude-haiku-lite": {"id": "anthropic/claude-haiku-lite", "name": "Claude Haiku Lite", "reasoning": false,
			"limit": {"context": 200000, "output": 32000}},
		"alibaba/qwen3.5-plus": {"id": "alibaba/qwen3.5-plus", "name": "Qwen3.5 Plus", "reasoning": true,
			"reasoning_options": [{"type": "toggle"}, {"type": "budget_tokens"}],
			"limit": {"context": 131072, "output": 8192}},
		"google/gemini-3.1-pro-preview": {"id": "google/gemini-3.1-pro-preview", "name": "Gemini 3.1 Pro Preview", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}],
			"limit": {"context": 1000000, "output": 65536}},
		"minimax/MiniMax-M2.7": {"id": "minimax/MiniMax-M2.7", "name": "MiniMax M2.7", "reasoning": true,
			"reasoning_options": [],
			"limit": {"context": 204800, "output": 24576}},
		"openai/gpt-5.5": {"id": "openai/gpt-5.5", "name": "GPT-5.5", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["none", "low", "medium", "high", "xhigh"]}],
			"limit": {"context": 272000, "output": 128000}}
	}`))
	if err != nil {
		t.Fatalf("parse test catalog: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if embedded, err := llm.Parse(data); err == nil {
			t.Cleanup(func() { llm.SetGlobalCatalogForTest(embedded) })
		}
	}
	stubProviderModelsFromCatalog(t)
}

// stubProviderModelsFromCatalog answers the live model list with the ids the
// installed catalog fixture carries for the provider being asked. Before plan
// 434 the built-in model page read that catalog itself; it now asks the provider
// (pickModel → providerModelOptions), so a fixture that installs a catalog also
// answers the list: the page a test drives keeps offering the ids it scripts, and
// no test reaches a network. The live path itself is proved by the tests that
// install their own answer (TestSetupPickModel*), which override this.
func stubProviderModelsFromCatalog(t *testing.T) {
	t.Helper()
	previous := listProviderModels
	listProviderModels = func(_ context.Context, in process.LLMModelInput) ([]string, error) {
		records := turn.ListModelCatalog(turn.ModelCatalogQuery{Provider: in.Provider})
		ids := make([]string, 0, len(records))
		for _, rec := range records {
			ids = append(ids, rec.APIModel)
		}
		return ids, nil
	}
	t.Cleanup(func() { listProviderModels = previous })
}

// fakeLogin is one running sign-in the setup drives: the registry hands it back
// before the flow has finished, and every answer it learns is readable while it
// runs, exactly as pkg/subscription's own handle behaves.
type fakeLogin struct {
	url     string
	code    string
	waitErr error
	// submitErr rejects the next pasted address, so a test can prove a rejected
	// paste leaves the sign-in running.
	submitErr error
	// waitRelease, when a test installs one, is the sign-in still waiting for the
	// person in the browser: Wait blocks on it until the test ends the flow (or
	// the wait context is cancelled).
	waitRelease chan error

	submitted []string
	canceled  bool
}

func newFakeLogin(url, code string) *fakeLogin {
	return &fakeLogin{url: url, code: code}
}

func (l *fakeLogin) AuthorizeURL() string { return l.url }
func (l *fakeLogin) UserCode() string     { return l.code }

func (l *fakeLogin) Submit(_ context.Context, pasted string) error {
	l.submitted = append(l.submitted, pasted)
	if l.submitErr != nil {
		err := l.submitErr
		l.submitErr = nil
		return err
	}
	return nil
}

func (l *fakeLogin) Wait(ctx context.Context) error {
	if l.waitRelease != nil {
		select {
		case err := <-l.waitRelease:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// The test's flow is already finished: nothing waits for a person here.
	if err := ctx.Err(); err != nil {
		return nil
	}
	return l.waitErr
}

func (l *fakeLogin) Cancel() { l.canceled = true }

// fakeSubscription is one registry entry the setup lists and drives: the probe,
// the flow, the listing and the write are all the test's to answer.
type fakeSubscription struct {
	id    string
	label string
	flows []string
	check turn.SignInCheck
	// checkFn answers each probe by its call number, so a test can model a
	// login whose state changes — the sign-in the flow just completed makes
	// the next probe usable, the way a real vendor would.
	checkFn func(call int) turn.SignInCheck
	login   *fakeLogin
	// panelLogin is a sign-in a test drives from another goroutine: the values it
	// publishes are read under a lock. When it is set, Start hands it back
	// instead of login.
	panelLogin *panelLogin

	offers      []subscription.Offer
	offersFn    func(call int) ([]subscription.Offer, error)
	provisionFn func(call int) error
	// offersNoteEn and offersNoteZh are what OffersNote answers for an empty
	// listing; empty leaves the surface's own wording.
	offersNoteEn string
	offersNoteZh string
	// account is who the stored sign-in names, hasAccount whether one is
	// stored, and accountErr what a failing read answers; logoutErr is what
	// the sign-out answers (nil removes the login). Neither capability is
	// optional on this stand-in — a test that needs a subscription without
	// them wraps it in accountlessSubscription.
	account    subscription.Account
	hasAccount bool
	accountErr error
	logoutErr  error
	// usage is the plan meter this sign-in reports, usageFound whether a login
	// is stored, and usageErr what a failing read answers. usageGate, when set,
	// holds the read until it is closed or the read is cancelled, so a case can
	// watch the page while the vendor is still thinking; usageCalls counts the
	// reads made.
	usage      subscription.Usage
	usageFound bool
	usageErr   error
	usageGate  chan struct{}
	usageCalls atomic.Int32

	probeCalls  int
	startCalls  int
	startedFlow string
	offerCalls  int
	provisioned [][]subscription.Offer
	options     []subscription.ProvisionOptions
	envs        []subscription.Env
	logoutCalls int
}

// Usage answers the plan meter with the stub's own windows.
func (s *fakeSubscription) Usage(ctx context.Context, _ subscription.Env) (subscription.Usage, bool, error) {
	s.usageCalls.Add(1)
	if s.usageGate != nil {
		select {
		case <-s.usageGate:
		case <-ctx.Done():
			return subscription.Usage{}, false, ctx.Err()
		}
	}
	return s.usage, s.usageFound, s.usageErr
}

// accountlessSubscription hides the account and sign-out capabilities a
// fakeSubscription always has, leaving only the base interface: the degradation
// a surface owes a subscription that implements neither.
type accountlessSubscription struct{ subscription.Subscription }

func (s *fakeSubscription) ID() string              { return s.id }
func (s *fakeSubscription) Label() (string, string) { return s.label, s.label }
func (s *fakeSubscription) Flows() []string         { return s.flows }

func (s *fakeSubscription) Probe(context.Context, subscription.Env) turn.SignInCheck {
	s.probeCalls++
	if s.checkFn != nil {
		return s.checkFn(s.probeCalls)
	}
	return s.check
}

func (s *fakeSubscription) Start(_ context.Context, _ subscription.Env, flow string) (subscription.Login, error) {
	s.startCalls++
	s.startedFlow = flow
	if s.panelLogin != nil {
		return s.panelLogin, nil
	}
	if s.login == nil {
		s.login = newFakeLogin("https://signin.example.test/authorize", "")
	}
	return s.login, nil
}

func (s *fakeSubscription) Offers(context.Context, subscription.Env) ([]subscription.Offer, error) {
	s.offerCalls++
	if s.offersFn != nil {
		return s.offersFn(s.offerCalls)
	}
	return s.offers, nil
}

// OffersNote explains an empty listing the way a real subscription with the
// capability does: the stub's own pair, empty by default.
func (s *fakeSubscription) OffersNote(context.Context, subscription.Env) (string, string) {
	return s.offersNoteEn, s.offersNoteZh
}

func (s *fakeSubscription) Provision(_ context.Context, env subscription.Env, offers []subscription.Offer, opts subscription.ProvisionOptions) ([]string, error) {
	s.envs = append(s.envs, env)
	s.provisioned = append(s.provisioned, offers)
	s.options = append(s.options, opts)
	if s.provisionFn != nil {
		if err := s.provisionFn(len(s.provisioned)); err != nil {
			return nil, err
		}
	}
	// Write the rows the way a real subscription's provisionRows does — the
	// capabilities its listing declared, the official default effort included —
	// so the ids name rows that exist and a test can prove the user's answer
	// lands over the official one (plan 311). A login-backed row holds no key; a
	// key-backed plan carries the one the user pasted (plan 281).
	ids := make([]string, len(offers))
	key := strings.TrimSpace(opts.Key)
	for i, offer := range offers {
		input := process.LLMModelInput{
			Provider:   offer.Provider,
			Model:      offer.Model,
			BaseURL:    offer.BaseURL,
			APIPath:    offer.APIPath,
			APIKey:     &key,
			Source:     s.id,
			SourcePlan: offer.Plan,
		}
		if levels, off := splitOfferEfforts(offer.Efforts); levels != nil || off {
			if levels != nil {
				input.CapEfforts = &levels
			}
			value := off
			if offer.ReasoningOff != nil {
				value = *offer.ReasoningOff
			}
			input.CapReasoningOff = &value
		}
		officialDefault := strings.TrimSpace(offer.DefaultEffort)
		input.CapDefaultEffort = &officialDefault
		id, err := process.UpsertLLMModel(context.Background(), env.DB, input)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	return ids, nil
}

func (s *fakeSubscription) RefreshKey(context.Context, subscription.Env, string) error {
	return subscription.ErrNoKeyToRefresh
}

// Account names the stored sign-in the way the real capability does: the
// account, whether one is stored, and the read's own error all under the test's
// control.
func (s *fakeSubscription) Account(context.Context, subscription.Env) (subscription.Account, bool, error) {
	return s.account, s.hasAccount, s.accountErr
}

// Logout answers the sign-out with the stub's own verdict, counting the calls.
func (s *fakeSubscription) Logout(context.Context, subscription.Env) error {
	s.logoutCalls++
	return s.logoutErr
}

// splitOfferEfforts separates the levels a listing names from the off switch it
// may also name, the rule pkg/subscription's own Provision follows: "none" is a
// capability the row keeps in its own column, never a level.
func splitOfferEfforts(efforts []string) ([]string, bool) {
	if efforts == nil {
		return nil, false
	}
	levels := make([]string, 0, len(efforts))
	off := false
	for _, effort := range efforts {
		level := strings.ToLower(strings.TrimSpace(effort))
		switch level {
		case "":
			continue
		case "none":
			off = true
			continue
		}
		levels = append(levels, level)
	}
	return levels, off
}

// chatGPTLike is the ChatGPT shape: a loopback callback flow, with the paste flow
// as its headless backup, and the Codex endpoint for every model it unlocks.
func chatGPTLike() *fakeSubscription {
	return &fakeSubscription{
		id: "chatgpt", label: "ChatGPT",
		flows: []string{subscription.FlowBrowserCallback, subscription.FlowPasteCallback},
		check: turn.SignInCheck{State: turn.SignInMissing},
		login: newFakeLogin("https://auth.openai.com/authorize?state=abc", ""),
		offers: []subscription.Offer{
			{Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-future", BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true},
			{Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-second", BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan"},
		},
	}
}

// qoderCNLike is a listing-driven sign-in's shape: the wire id the row is
// written with, the vendor's own name for it, and — on one row — no name at
// all, which is the case the wire id has to cover.
func qoderCNLike() *fakeSubscription {
	return &fakeSubscription{
		id: "qodercn", label: "Qoder CN",
		flows: []string{subscription.FlowBrowserCallback, subscription.FlowDeviceCode},
		check: turn.SignInCheck{State: turn.SignInUsable},
		login: newFakeLogin("https://qoder.com.cn/authorize", ""),
		offers: []subscription.Offer{
			{Subscription: "qodercn", Provider: "qodercn", Model: "auto", Name: "Auto", BaseURL: "https://gateway.qoder.com.cn", APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation", ContextWindow: 1000000, Default: true},
			{Subscription: "qodercn", Provider: "qodercn", Model: "qmodel_38max", Name: "Qwen3.8-Max", BaseURL: "https://gateway.qoder.com.cn", APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation", ContextWindow: 1000000},
			{Subscription: "qodercn", Provider: "qodercn", Model: "dmodel", BaseURL: "https://gateway.qoder.com.cn", APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation", ContextWindow: 1000000},
		},
	}
}

// openCodeLike is the OpenCode Go shape: a device code and nothing else.
func openCodeLike() *fakeSubscription {
	base := opencode.ProviderBaseURL("opencode-go")
	return &fakeSubscription{
		id: "opencode-go", label: "OpenCode",
		flows: []string{subscription.FlowDeviceCode},
		check: turn.SignInCheck{State: turn.SignInMissing},
		login: newFakeLogin("https://opencode.ai/auth", "QK7M-2PLX"),
		offers: []subscription.Offer{
			{Subscription: "opencode-go", Provider: "opencode-go", Model: "glm-5.3", BaseURL: base, APIPath: "/chat/completions", Plan: "go", PlanLabel: "Go", Default: true},
			{Subscription: "opencode-go", Provider: "opencode-go", Model: "kimi-k3", BaseURL: base, APIPath: "/chat/completions", Plan: "go", PlanLabel: "Go"},
		},
	}
}

// volcengineLike is the shape plan 281's Volcengine Ark has: a device code, offers
// that ask for a key the vendor never returns, and a write that refuses until it
// is given one.
func volcengineLike() *fakeSubscription {
	sub := &fakeSubscription{
		id: "volcengine", label: "Volcengine Ark",
		flows: []string{subscription.FlowDeviceCode},
		check: turn.SignInCheck{State: turn.SignInMissing},
		login: newFakeLogin("https://signin.volcengine.com/device?user_code=ABCD-1234", "ABCD-1234"),
		offers: []subscription.Offer{
			{Subscription: "volcengine", Provider: "volcengine", Model: "doubao-seed-2.1-pro",
				BaseURL: "https://ark.cn-beijing.volces.com/api/coding", APIPath: "/v1/messages",
				Plan: "coding-plan", PlanLabel: "Coding Plan", KeyRequired: true, Default: true},
		},
	}
	sub.provisionFn = func(attempt int) error {
		if attempt == 1 {
			return subscription.ErrPlanKeyRequired{
				Plan: "coding-plan", PlanLabel: "Coding Plan",
				ConsoleURL: "https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey",
			}
		}
		return nil
	}
	return sub
}

// withSubscriptions replaces the sign-in registry the setup lists and drives,
// for one test.
func withSubscriptions(t *testing.T, subs ...subscription.Subscription) {
	t.Helper()
	previous := subscriptions
	subscriptions = func() []subscription.Subscription { return subs }
	t.Cleanup(func() { subscriptions = previous })
}

// browserMachine makes this machine one with a browser the user can see, and
// records every URL handed to it instead of opening anything.
func browserMachine(t *testing.T) *[]string {
	t.Helper()
	opened := []string{}
	previousOpener, previousBrowser := browserOpener, localBrowser
	browserOpener = func(url string, _ func(error)) error {
		opened = append(opened, url)
		return nil
	}
	localBrowser = func() bool { return true }
	t.Cleanup(func() { browserOpener, localBrowser = previousOpener, previousBrowser })
	return &opened
}

// headlessMachine makes this machine one with no browser of its own — an SSH
// session — and records anything that would have been opened.
func headlessMachine(t *testing.T) *[]string {
	t.Helper()
	opened := browserMachine(t)
	localBrowser = func() bool { return false }
	return opened
}

// setupTestConfig is a throwaway install: the home the setup reads, and the
// config whose state database the rows land in. Every flow that reaches the save
// needs one — the review asks that database whether the row already exists.
func setupTestConfig(t *testing.T, selector SetupSelector) PromptConfig {
	t.Helper()
	home := t.TempDir()
	return PromptConfig{Selector: selector, Output: io.Discard, Home: home, ConfigPath: filepath.Join(home, "forebrain.yaml")}
}

// subscriptionStartPage is the page a test run of the wizard starts on for
// sub's saved state: a stored login that stands goes straight to the models it
// unlocked (the account page has its own tests, so an existing case does not
// walk it unless it is what the case is about), a dead login starts on the
// account page — signing in again from it is the case — and no login signs in.
// A state-driven check answers for its first probe, without spending one.
func subscriptionStartPage(sub *fakeSubscription) int {
	check := sub.check
	if sub.checkFn != nil {
		check = sub.checkFn(1)
	}
	switch check.State {
	case turn.SignInUsable, turn.SignInUnreachable:
		return setupPageOffers
	case turn.SignInDead:
		return setupPageAccount
	default:
		return setupPageCredentials
	}
}

// runSubscriptionSetup runs the model setup from the page its saved state
// starts on, with a subscription already chosen, saving at the offers page.
func runSubscriptionSetup(t *testing.T, cfg PromptConfig, sub *fakeSubscription) (process.Options, bool, error) {
	t.Helper()
	withSubscriptions(t, sub)
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.page = subscriptionStartPage(sub)
	return setup.run()
}

// indexSelector answers the provider page by row index and records the row the
// page opened on, which is what a label cannot say when two rows share one.
type indexSelector struct {
	*fakeSelector
	answers  []int
	at       int
	defaults []int
}

func (s *indexSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	s.defaults = append(s.defaults, defaultIdx)
	if s.at >= len(s.answers) {
		return -1, false, nil
	}
	answer := s.answers[s.at]
	s.at++
	if answer < 0 {
		return -1, false, nil
	}
	return answer, true, nil
}

// The first page is three groups in this order: the sign-ins the registry
// lists, the providers reached with a key, and the custom form. The sign-in
// group is the registry's alone — a provider that only takes a key never
// appears in it.
func TestProviderPageListsThreeGroups(t *testing.T) {
	sub := chatGPTLike()
	withSubscriptions(t, sub)
	setup := newLLMSetup(PromptConfig{Selector: &fakeSelector{}, Output: io.Discard, Home: t.TempDir()})
	rows := setup.providerRows()

	var categories []string
	for _, row := range rows {
		if len(categories) == 0 || categories[len(categories)-1] != row.item.Category {
			categories = append(categories, row.item.Category)
		}
	}
	want := []string{providerSignInCategory, providerAPIKeyCategory, providerCustomCategory}
	if !reflect.DeepEqual(categories, want) {
		t.Fatalf("first page groups = %#v, want %#v", categories, want)
	}
	if rows[0].item.Label != "ChatGPT" {
		t.Fatalf("first sign-in row = %q", rows[0].item.Label)
	}
	last := rows[len(rows)-1]
	if last.item.Label != "Custom model" || last.choice.Provider != appcfg.CustomProvider || !last.choice.Custom {
		t.Fatalf("custom row = %+v", last)
	}
	// No sign-in provider is reachable from the API key group.
	for _, row := range rows {
		if row.item.Category != providerAPIKeyCategory {
			continue
		}
		options := []providerChoice{row.choice}
		if row.group != nil {
			options = row.group.Options
		}
		for _, option := range options {
			if appcfg.CredentialsBackedProvider(option.Provider) {
				t.Fatalf("api key group offers the sign-in-backed provider %q", option.Provider)
			}
			if option.APIKeyLabel == "" {
				t.Fatalf("api key choice %+v asks for no key", option)
			}
		}
	}
}

// A subscription this machine is already signed in to names the account beside
// its row, and the answer is asked once: the account page reads it again from
// the same read. The name is the login's signal — the row carries no separate
// state word.
func TestProviderPageShowsTheAccountBesideTheSignIn(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test", Detail: "plus"}
	withSubscriptions(t, sub)
	setup := newLLMSetup(PromptConfig{Selector: &fakeSelector{}, Output: io.Discard, Home: t.TempDir()})
	rows := setup.providerRows()
	if rows[0].item.Description != "dev@example.test" {
		t.Fatalf("signed-in row = %+v, want the account beside the label", rows[0].item)
	}
	if rows[0].item.Status != "" {
		t.Fatalf("signed-in row carries a status %q, want none: the name is the signal", rows[0].item.Status)
	}
	if sub.probeCalls != 1 {
		t.Fatalf("probe calls = %d, want one", sub.probeCalls)
	}
	// The page shown again does not pay for the vendor's listing twice.
	setup.providerRows()
	if sub.probeCalls != 1 {
		t.Fatalf("probe calls = %d, want the cached answer", sub.probeCalls)
	}

	// A login that reads no account leaves the row as plain as a sign-in that
	// was never made: a sign-in that stands is named by its account alone, and
	// the words it has are for the ones that need work (see the test below).
	sub.hasAccount = false
	plain := newLLMSetup(PromptConfig{Selector: &fakeSelector{}, Output: io.Discard, Home: t.TempDir()})
	withSubscriptions(t, sub)
	rows = plain.providerRows()
	if rows[0].item.Description != "" || rows[0].item.Status != "" {
		t.Fatalf("accountless row = %+v, want only the label", rows[0].item)
	}
	if sub.probeCalls != 2 {
		t.Fatalf("probe calls = %d, want one for the new setup", sub.probeCalls)
	}
}

// The row says what the plugin's accounts page and the web's sign-in list say:
// a sign-in that no longer works, and one that was never made, are stated on
// the row; a sign-in that stands — a catalogue the vendor could not be asked
// about included — is named by its account alone (owner 2026-12-01).
func TestProviderPageStatesTheSignInsThatNeedWork(t *testing.T) {
	sub := chatGPTLike()
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test", Detail: "plus"}
	withSubscriptions(t, sub)

	description := func(check turn.SignInCheck) string {
		t.Helper()
		sub.check = check
		setup := newLLMSetup(PromptConfig{Selector: &fakeSelector{}, Output: io.Discard, Home: t.TempDir()})
		return setup.providerRows()[0].item.Description
	}

	if got := description(turn.SignInCheck{State: turn.SignInDead}); got != "dev@example.test, sign-in no longer works" {
		t.Fatalf("dead row = %q, want the account and the word", got)
	}
	// The credential was never refused, only its catalogue could not be read:
	// every surface carries on with this login instead of calling it broken.
	if got := description(turn.SignInCheck{State: turn.SignInUnreachable}); got != "dev@example.test" {
		t.Fatalf("unreachable row = %q, want the account alone", got)
	}
	if got := description(turn.SignInCheck{State: turn.SignInUsable}); got != "dev@example.test" {
		t.Fatalf("signed-in row = %q, want the account alone", got)
	}
	sub.hasAccount = false
	if got := description(turn.SignInCheck{State: turn.SignInMissing}); got != "not signed in" {
		t.Fatalf("signed-out row = %q, want the word", got)
	}
	if got := description(turn.SignInCheck{State: turn.SignInDead}); got != "sign-in no longer works" {
		t.Fatalf("nameless dead row = %q, want the word alone", got)
	}
}

// Choosing a subscription signs in, shows the models it unlocked with the
// endpoint each one sends to, and writes only the model the user chose — one
// flow configures one model, and the rows it already held keep everything they
// had (plan 311).
func TestConfigureSubscriptionAddsTheModelsTheUserTicks(t *testing.T) {
	sub := chatGPTLike()
	opened := browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{"gpt-second", subagentsNo}}
	cfg := setupTestConfig(t, selector)
	// The other model was configured earlier and must not be written again.
	otherID := offerRowSeed(t, cfg, sub, sub.offers[0], "sk-earlier-row")
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 1 || sub.startedFlow != subscription.FlowBrowserCallback {
		t.Fatalf("starts = %d flow %q, want the browser callback", sub.startCalls, sub.startedFlow)
	}
	if len(*opened) != 1 || (*opened)[0] != sub.login.url {
		t.Fatalf("opened %v, want the flow's authorize URL %q", *opened, sub.login.url)
	}
	if len(sub.provisioned) != 1 || len(sub.provisioned[0]) != 1 || sub.provisioned[0][0].Model != "gpt-second" {
		t.Fatalf("provisioned %+v, want the one model chosen", sub.provisioned)
	}
	if sub.envs[0].DB == nil || sub.envs[0].Home == "" {
		t.Fatalf("provision env = %+v, want the home and its state database", sub.envs[0])
	}
	if opts.Provider != "chatgpt" || opts.Model != "gpt-second" || opts.BaseURL != openai.CodexBaseURL || opts.APIPath != "/responses" {
		t.Fatalf("options = %+v", opts)
	}
	// The model page names each model and nothing is ticked: one row is chosen,
	// not a batch.
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"gpt-future", "gpt-second"}) {
		t.Fatalf("offer rows = %#v", got)
	}
	// It opens on the row the registry marks as the plan's default.
	if got := selector.selectDefaults[0]; got != "gpt-future" {
		t.Fatalf("open row = %q, want the plan's default", got)
	}
	if !strings.HasPrefix(selector.selectLabels[0], "ChatGPT\nChoose the model to add; each row shows where requests go.") {
		t.Fatalf("offers page title = %q", selector.selectLabels[0])
	}
	// The earlier row is exactly as it was: same key, same model, same source.
	other := readRow(t, cfg, otherID)
	if other.Model != "gpt-future" || other.APIKey != "sk-earlier-row" || other.Source != sub.id {
		t.Fatalf("the other row = %+v, want it untouched", other)
	}
}

// The model page calls each model what the vendor calls it, falling back to the
// wire id only where the listing named none. What is written is still the wire
// id: a display name never becomes a model.
func TestOffersPageLabelsModelsByVendorName(t *testing.T) {
	sub := qoderCNLike()
	// The rows are login-backed: a provider nothing registered would need an API
	// key the page never asks for, and the write would fail on every retry.
	appcfg.ResetProviderPluginsForTest()
	t.Cleanup(appcfg.ResetProviderPluginsForTest)
	appcfg.RegisterProviderPlugin(appcfg.BuiltinProvider{
		ID: "qodercn", Label: "Qoder CN", LabelZH: "Qoder CN", LoginBacked: true,
		Endpoints: []appcfg.ProviderEndpoint{{BaseURL: "https://gateway.qoder.com.cn"}},
	})
	selector := &fakeSelector{selects: []string{"Qwen3.8-Max", subagentsNo}}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	want := []string{"Auto", "Qwen3.8-Max", "dmodel"}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("offer rows = %#v, want %#v", got, want)
	}
	// What is written is still the wire id: a display name never becomes a model.
	if opts.Model != "qmodel_38max" || len(sub.provisioned) != 1 || sub.provisioned[0][0].Model != "qmodel_38max" {
		t.Fatalf("options = %+v provisioned = %+v", opts, sub.provisioned)
	}
}

// A machine that stores a sign-in — whatever its state, dead included, because
// a dead login is exactly the one the account page offers to remove — walks the
// account page between the list of sign-ins and the models. Only a machine with
// no login signs in, so that page is the one the flow keeps. This listing names
// no thinking level, so the level page is not part of the flow at all (owner
// 2026-12-03: 无档位时不显示该字段).
func TestSubscriptionFlowDropsSettledSignInPage(t *testing.T) {
	loginPages := []int{setupPageProvider, setupPageAccount, setupPageOffers, setupPageSubagents, setupPageReview}
	noLoginPages := []int{setupPageProvider, setupPageCredentials, setupPageOffers, setupPageSubagents, setupPageReview}
	for _, tc := range []struct {
		name  string
		check *turn.SignInCheck
		want  []int
	}{
		{name: "a login that lists its models", check: &turn.SignInCheck{State: turn.SignInUsable}, want: loginPages},
		{name: "a login whose listing failed", check: &turn.SignInCheck{State: turn.SignInUnreachable}, want: loginPages},
		{name: "no login", check: &turn.SignInCheck{State: turn.SignInMissing}, want: noLoginPages},
		{name: "a dead login", check: &turn.SignInCheck{State: turn.SignInDead}, want: loginPages},
		{name: "not probed yet", want: noLoginPages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := qoderCNLike()
			withSubscriptions(t, sub)
			setup := newLLMSetup(PromptConfig{Selector: &fakeSelector{}, Output: io.Discard, Home: t.TempDir()})
			setup.setChoice(subscriptionChoice(sub))
			if tc.check != nil {
				setup.probes = map[string]turn.SignInCheck{sub.ID(): *tc.check}
			}
			if got := setup.flowPages(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("pages = %v, want %v", got, tc.want)
			}
		})
	}
}

// A listing whose model names thinking levels keeps the level page, between the
// model list and the authorization.
func TestSubscriptionFlowKeepsTheEffortPageForAModelWithLevels(t *testing.T) {
	sub := qoderCNLike()
	sub.offers[0].Efforts = []string{"low", "medium", "high"}
	sub.offers[0].DefaultEffort = "medium"
	withSubscriptions(t, sub)
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.probes = map[string]turn.SignInCheck{sub.ID(): {State: turn.SignInUsable}}
	setup.offers = sub.offers
	setup.selectedOfferIdx = 0
	defer setup.closeState()

	want := []int{setupPageProvider, setupPageAccount, setupPageOffers, setupPageEffort, setupPageSubagents, setupPageReview}
	if got := setup.flowPages(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
}

// Esc on the list of models steps back to the account page, and Esc there
// steps back to the list of sign-ins: a stored login owns one page between
// them, and the person walks back through it rather than around it.
func TestEscOnOffersPageReturnsToProviderPage(t *testing.T) {
	sub := qoderCNLike()
	selector := &fakeSelector{}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	if ok {
		t.Fatal("the setup saved itself after Esc on the model list")
	}
	if len(selector.selectLabels) != 3 {
		t.Fatalf("pages drawn = %#v, want the model list, the account page, then the sign-in list", selector.selectLabels)
	}
	if !strings.HasPrefix(selector.selectLabels[0], "Qoder CN\nCho") {
		t.Fatalf("first page = %#v, want the model list", selector.selectLabels[0])
	}
	if !strings.HasPrefix(selector.selectLabels[1], "Qoder CN\nThis sign-in stands; no account name is stored.") {
		t.Fatalf("the page the first Esc landed on = %#v, want the account page", selector.selectLabels[1])
	}
	if !strings.HasPrefix(selector.selectLabels[2], "Connect a model") {
		t.Fatalf("the page the second Esc landed on = %#v, want the list of sign-ins", selector.selectLabels[2])
	}
	if len(selector.multiLabels) != 0 {
		t.Fatalf("check lists = %#v, one model is chosen from a list, not ticked", selector.multiLabels)
	}
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d, a login this machine holds must not sign in again", sub.startCalls)
	}
	if len(sub.provisioned) != 0 {
		t.Fatalf("provisioned %+v, Esc writes nothing", sub.provisioned)
	}
	if opts.Provider != "" {
		t.Fatalf("options = %+v, want none written", opts)
	}
}

// runAccountPageSetup runs the wizard from the account page of a subscription
// whose probe answer is sub's, for the tests that are about that page. The plan
// meter is prefetched the way run() asks for it — beside the page, never in
// front of it — and joined here, so a page that carries a meter is drawn with
// it.
func runAccountPageSetup(t *testing.T, cfg PromptConfig, sub *fakeSubscription) (process.Options, bool, error) {
	t.Helper()
	return runAccountPageSetupAwaiting(t, cfg, sub, true)
}

// runAccountPageSetupAwaiting is runAccountPageSetup with the prefetch joined
// only when await is set: the case that watches a page drawn while the vendor is
// still thinking starts the read and leaves it in flight.
func runAccountPageSetupAwaiting(t *testing.T, cfg PromptConfig, sub *fakeSubscription, await bool) (process.Options, bool, error) {
	t.Helper()
	_, opts, ok, err := accountPageSetup(t, cfg, sub, await)
	return opts, ok, err
}

// accountPageSetup is runAccountPageSetupAwaiting with the setup itself, so a
// case can read what the setup cached after the flow ended.
func accountPageSetup(t *testing.T, cfg PromptConfig, sub *fakeSubscription, await bool) (*llmSetup, process.Options, bool, error) {
	t.Helper()
	withSubscriptions(t, sub)
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.startUsagePrefetch(context.Background())
	if await {
		setup.waitUsagePrefetch()
	}
	setup.page = setupPageAccount
	opts, ok, err := setup.run()
	return setup, opts, ok, err
}

// cachedUsage is what a setup holds for one sign-in's meter, without asking
// the vendor again: the answer a late read would have written.
func cachedUsage(setup *llmSetup, id string) string {
	setup.usageMu.Lock()
	defer setup.usageMu.Unlock()
	return setup.usage[id]
}

// The account page names who is signed in, and Continue takes the wizard to
// the models without paying for a sign-in.
func TestAccountPageContinueReachesTheOffers(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test", Detail: "plus"}
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	opts, ok, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d, Continue must not sign in again", sub.startCalls)
	}
	if opts.Model != "gpt-future" {
		t.Fatalf("model = %q, want the offers page's row", opts.Model)
	}
	if !strings.HasPrefix(selector.selectLabels[0], "ChatGPT\nSigned in as dev@example.test.") {
		t.Fatalf("account page title = %#v", selector.selectLabels[0])
	}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{accountContinue, accountSwitch, accountSignOut}) {
		t.Fatalf("account page options = %#v, want continue, switch and sign out", got)
	}
}

// The account page carries the plan's remaining allowance when the sign-in
// meters one: one line under the account, "5h 58%  wk ∞", figures only.
func TestAccountPageShowsThePlanMeter(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	percent := 58
	sub.usageFound = true
	sub.usage = subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
		{Kind: subscription.UsageWeekly, Unlimited: true},
	}}
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	if _, _, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub); err != nil {
		t.Fatalf("configure: %v", err)
	}
	title := selector.selectLabels[0]
	if !strings.Contains(title, "5h 58%  wk ∞") {
		t.Fatalf("account page title = %q, want the plan meter", title)
	}
}

// The account page is drawn while the vendor is still thinking: the meter is
// read beside the page, never in front of it, and a read still in flight when
// the page leaves is cancelled and joined.
func TestAccountPageNeverWaitsForThePlanMeter(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	percent := 58
	sub.usageFound = true
	sub.usage = subscription.Usage{Windows: []subscription.UsageWindow{{Kind: subscription.UsageInterval, RemainingPercent: &percent}}}
	sub.usageGate = make(chan struct{})
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	done := make(chan error, 1)
	go func() {
		_, _, err := runAccountPageSetupAwaiting(t, setupTestConfig(t, selector), sub, false)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the account page waited for the plan meter")
	}
	if sub.usageCalls.Load() != 1 {
		t.Fatalf("usage reads = %d, want exactly 1 (asked beside the page)", sub.usageCalls.Load())
	}
	if strings.Contains(selector.selectLabels[0], "58%") {
		t.Fatalf("account page title = %q, want no meter before the vendor answered", selector.selectLabels[0])
	}
	if !strings.Contains(selector.selectLabels[0], "Signed in as dev@example.test") {
		t.Fatalf("account page title = %q, want the account line", selector.selectLabels[0])
	}
}

// A vendor that will not answer leaves the page without a meter, and the
// account line above it stands.
func TestAccountPageWithoutAPlanMeterShowsTheAccountAlone(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	sub.usageFound = true
	sub.usageErr = errors.New("auth failed")
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	if _, _, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub); err != nil {
		t.Fatalf("configure: %v", err)
	}
	title := selector.selectLabels[0]
	if strings.Contains(title, "∞") || strings.Contains(title, "58%") {
		t.Fatalf("account page title = %q, want no meter", title)
	}
	if !strings.Contains(title, "Signed in as dev@example.test") {
		t.Fatalf("account page title = %q, want the account line", title)
	}
}

// The plan meter shows what is left and when each window refills: the rolling
// window the time of day when it refills today, its date and time when it
// refills later; the weekly window its date. The figures are the ones the
// meter has always drawn.
func TestUsageMeterLineShowsTheResets(t *testing.T) {
	percent := 100
	zero := 0
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent,
			ResetsAt: time.Date(2026, 12, 12, 15, 4, 0, 0, time.Local)},
		{Kind: subscription.UsageWeekly, RemainingPercent: &zero,
			ResetsAt: time.Date(2026, 12, 20, 8, 0, 0, 0, time.Local)},
	}}, now)
	if line != "5h 100% 15:04  wk 0% 2026-12-20" {
		t.Fatalf("the meter = %q, want the figures and both resets", line)
	}
}

// A rolling window that refills later shows its date and the time, not the
// time alone: the time alone would name a day it does not belong to.
func TestUsageMeterLineShowsTheDateOfALaterReset(t *testing.T) {
	percent := 100
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent,
			ResetsAt: time.Date(2026, 12, 20, 15, 4, 0, 0, time.Local)},
	}}, now)
	if line != "5h 100% 2026-12-20 15:04" {
		t.Fatalf("the meter = %q, want the date and the time", line)
	}
}

// A vendor that published no moment shows nothing after the figures: no zero
// time, no year nobody lived in.
func TestUsageMeterLineOmitsAMissingReset(t *testing.T) {
	percent := 58
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
		{Kind: subscription.UsageWeekly, RemainingPercent: &percent,
			ResetsAt: time.Date(1970, 1, 1, 0, 0, 0, 0, time.Local)},
	}}, now)
	if line != "5h 58%  wk 58%" {
		t.Fatalf("the meter = %q, want the figures alone", line)
	}
	if strings.Contains(line, "·") {
		t.Fatalf("usage meter line draws a middle-dot connector: %q", line)
	}
}

// A window kind this build cannot word is left out rather than labelled as
// the rolling one.
func TestUsageMeterLineSkipsAnUnknownWindowKind(t *testing.T) {
	percent := 58
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageWindowKind("monthly"), RemainingPercent: &percent},
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
	}}, now)
	if line != "5h 58%" {
		t.Fatalf("the meter = %q, want the known window alone", line)
	}
}

// An unlimited window still reads as one: the reset rides on the figure.
func TestUsageMeterLineKeepsTheUnlimitedFigure(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, Unlimited: true},
		{Kind: subscription.UsageWeekly, Unlimited: true},
	}}, now)
	if line != "5h ∞  wk ∞" {
		t.Fatalf("the meter = %q, want the unlimited figures", line)
	}
}

// A plan that meters each model on its own draws one share per model and the
// shared reset date: the model names are the data, and the window labels do
// not apply to them.
func TestUsageMeterLineShowsOneSharePerModel(t *testing.T) {
	percent, half := 100, 50
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Models: []subscription.ModelUsage{
		{Model: "GLM-5.4", Name: "GLM-5.4", RemainingPercent: &percent,
			ResetsAt: time.Date(2026, 12, 14, 8, 0, 0, 0, time.Local)},
		{Model: "GLM-5.3-Flash", RemainingPercent: &half,
			ResetsAt: time.Date(2026, 12, 14, 8, 0, 0, 0, time.Local)},
	}}, now)
	if line != "GLM-5.4 100%  GLM-5.3-Flash 50%  2026-12-14" {
		t.Fatalf("the meter = %q, want one share per model and the reset date", line)
	}
}

// The per-model reset shows the time of day when the buckets refill today.
func TestUsageMeterLineShowsTheTimeOfTodaysModelReset(t *testing.T) {
	percent := 100
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Models: []subscription.ModelUsage{
		{Model: "GLM-5.4", RemainingPercent: &percent,
			ResetsAt: time.Date(2026, 12, 12, 15, 4, 0, 0, time.Local)},
	}}, now)
	if line != "GLM-5.4 100%  15:04" {
		t.Fatalf("the meter = %q, want today's time of day", line)
	}
}

// A model that published no share, and a row that names no model at all, are
// left out rather than drawn as an empty figure.
func TestUsageMeterLineSkipsAModelWithoutAShare(t *testing.T) {
	percent := 100
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Models: []subscription.ModelUsage{
		{Model: "GLM-5.4"},
		{Name: "no id"},
		{Model: "GLM-5.2", RemainingPercent: &percent},
	}}, now)
	if line != "GLM-5.2 100%" {
		t.Fatalf("the meter = %q, want the one model that has a share", line)
	}
}

// A plan with no models leaves the window meter exactly as it was.
func TestUsageMeterLineWithoutModelsKeepsTheWindowMeter(t *testing.T) {
	percent := 58
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	line := usageMeterLineAt(subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
	}}, now)
	if line != "5h 58%" {
		t.Fatalf("the meter = %q, want the window figures alone", line)
	}
}

func TestSignInRowShowsOnlyTheAccountName(t *testing.T) {
	for _, acct := range []subscription.Account{
		{Name: "dev@example.test"},
		{Name: "dev@example.test", Detail: "plus"},
		{Name: "dev@example.test", PlanExpiresAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)},
		{Name: "dev@example.test", Detail: "ZCODE WEEKEND BUILD", PlanExpiresAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)},
		{Name: "OPENCODE_API_KEY", EnvKey: true, Detail: "environment"},
		{Name: "Dev (work)", Detail: "personal"},
	} {
		if line := signInRowDescription(turn.SignInUsable, acct, true); line != acct.Name {
			t.Errorf("the account line = %q, want only %q", line, acct.Name)
		}
	}
}

// A late answer must not bring the meter back: a sign-out forgets the id
// while the read is still in flight, and the answer that arrives afterwards
// belongs to a login that is gone.
func TestUsageGateDropsALateAnswerAfterTheSignInWasForgotten(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	percent := 58
	sub.usageFound = true
	sub.usage = subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
	}}
	sub.usageGate = make(chan struct{})

	withSubscriptions(t, sub)
	setup := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	// askUsage opens the state database through the setup; run() is the usual
	// closer and this test does not call it. Windows cannot remove the file
	// while the handle is open.
	t.Cleanup(setup.closeState)
	setup.askUsage(context.Background(), sub)
	// The sign-out forgets the id while the vendor is still thinking.
	setup.forgetSubscription(sub.ID())
	close(sub.usageGate)
	setup.waitUsagePrefetch()

	if line := cachedUsage(setup, sub.ID()); line != "" {
		t.Fatalf("the meter = %q, want none: the late answer belongs to a login that is gone", line)
	}
}

// An account switch forgets the old sign-in's answers, and the read that was
// still in flight belongs to the login that was replaced: its late answer
// must not bring the old meter back.
func TestAccountPageSwitchDropsTheLateUsageAnswer(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "old@example.test"}
	percent := 58
	sub.usageFound = true
	sub.usage = subscription.Usage{Windows: []subscription.UsageWindow{
		{Kind: subscription.UsageInterval, RemainingPercent: &percent},
	}}
	sub.usageGate = make(chan struct{})
	sub.offersFn = func(int) ([]subscription.Offer, error) {
		// The switch has forgotten the old sign-in by now, so the read that
		// was in flight answers for a login that is gone.
		close(sub.usageGate)
		return []subscription.Offer{{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-switched",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
		}}, nil
	}
	browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{accountSwitch, "gpt-switched", subagentsNo}}
	setup, _, ok, err := accountPageSetup(t, setupTestConfig(t, selector), sub, false)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if line := cachedUsage(setup, sub.ID()); line != "" {
		t.Fatalf("the meter = %q, want none: the old sign-in's answer must not come back", line)
	}
}

// The three GLM models carry the facts their listing declares, and the picker
// shows them under the endpoint. A listing that declares nothing new adds
// nothing to the row.
func TestOfferFactsCarryTheListingsFacts(t *testing.T) {
	yes, no := true, false
	offers := []subscription.Offer{
		{Provider: "zcode", Model: "GLM-5.4", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages",
			ContextWindow: 500000, MaxOutputTokens: 128000,
			Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true, llm.ModalityVideo: true,
				llm.ModalityPDF: true, llm.ModalityAudio: false,
			},
			SupportsToolCall: &yes, SupportsNativeWebSearch: &yes,
			SupportsMidConversationSystem: &yes, SupportsJSONSchemaOutput: &no},
		{Provider: "zcode", Model: "GLM-5.3", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages",
			ContextWindow: 500000, MaxOutputTokens: 128000,
			Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
			Modalities: llm.Modalities{llm.ModalityImage: true}},
		{Provider: "zcode", Model: "GLM-5.3-Flash", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages",
			ContextWindow: 1000000, MaxOutputTokens: 128000,
			Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
			Modalities: llm.Modalities{
				llm.ModalityImage: true, llm.ModalityVideo: true,
				llm.ModalityPDF: true, llm.ModalityAudio: false,
			}},
		{Provider: "legacy", Model: "old-model", BaseURL: "https://legacy.example.test", APIPath: "/chat"},
	}
	want := []string{
		"https://api.z.ai/api/coding/paas/v4/messages  500k window out 128k low/high/max Images, PDF, Video",
		"https://api.z.ai/api/coding/paas/v4/messages  500k window out 128k low/high/max Images",
		"https://api.z.ai/api/coding/paas/v4/messages  1M window out 128k low/high/max Images, PDF, Video",
		"https://legacy.example.test/chat",
	}
	for i, offer := range offers {
		if got := offerDescription(offer); got != want[i] {
			t.Fatalf("the row for %s = %q, want %q", offer.Model, got, want[i])
		}
	}
}

// The review lists what the listing declared about the model: its window and
// output budget, the levels it offers, the inputs it takes and the extra
// capabilities it stated as true. A false or unknown answer is not a feature.
func TestReviewFactsListTheListingsFacts(t *testing.T) {
	yes, no := true, false
	setup := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	setup.offers = []subscription.Offer{{
		Provider: "zcode", Model: "GLM-5.4", BaseURL: "https://api.z.ai/api/coding/paas/v4", APIPath: "/messages",
		ContextWindow: 500000, MaxOutputTokens: 128000,
		Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
		Modalities: llm.Modalities{
			llm.ModalityImage: true, llm.ModalityVideo: true,
			llm.ModalityPDF: true, llm.ModalityAudio: false,
		},
		SupportsToolCall: &yes, SupportsNativeWebSearch: &yes,
		SupportsMidConversationSystem: &yes, SupportsJSONSchemaOutput: &no,
	}}
	setup.selectedOfferIdx = 0
	// The listing's own default is what the level page opens on, and what the
	// review then names.
	setup.defaultEffort = "max"
	setup.effortAnswered = true
	setup.effortIdentity = setup.effortTargetFor().key()

	facts := map[string]string{}
	for _, fact := range setup.reviewFacts() {
		facts[fact.Label] = fact.Value
	}
	want := map[string]string{
		"Model data":                "500k window, out 128k",
		"Supported thinking levels": "low, high, max",
		"Supported inputs":          "Images, PDF, Video",
		"Model features":            "Tool calls, Native web search, Mid-conversation system",
		"Default reasoning effort":  "max",
	}
	for label, value := range want {
		if facts[label] != value {
			t.Fatalf("review %s = %q, want %q (all: %+v)", label, facts[label], value, facts)
		}
	}
	if strings.Contains(facts["Model features"], "JSON") {
		t.Fatalf("review features = %q, want the false answer left out", facts["Model features"])
	}
}

// A listing that declares nothing new leaves the review's own lines empty
// rather than filling them with a guess.
func TestReviewFactsOfASparseOfferCarryNoGuesses(t *testing.T) {
	setup := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	setup.offers = []subscription.Offer{{
		Provider: "legacy", Model: "old-model", BaseURL: "https://legacy.example.test", APIPath: "/chat",
	}}
	setup.selectedOfferIdx = 0

	facts := map[string]string{}
	for _, fact := range setup.reviewFacts() {
		facts[fact.Label] = fact.Value
	}
	if facts["Model data"] != "Not stated" {
		t.Fatalf("review Model data = %q, want Not stated", facts["Model data"])
	}
	if facts["Supported thinking levels"] != "Not set" {
		t.Fatalf("review levels = %q, want Not set", facts["Supported thinking levels"])
	}
	if facts["Supported inputs"] != "None" {
		t.Fatalf("review inputs = %q, want None", facts["Supported inputs"])
	}
	if _, listed := facts["Model features"]; listed {
		t.Fatalf("review features = %q, want no line at all", facts["Model features"])
	}
}

// A confirmed sign-out removes the login and lands the person on the list of
// sign-ins with the wizard alive — the page it removed is simply gone from the
// flow. The confirmation says what a sign-out costs: the login, and the models
// it added until the person signs in again.
func TestAccountPageSignOutRemovesTheLoginAndReturnsToProvider(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{accountSignOut}}
	opts, ok, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	if ok {
		t.Fatal("the setup saved after a sign-out")
	}
	if sub.logoutCalls != 1 {
		t.Fatalf("logouts = %d, want one", sub.logoutCalls)
	}
	if !strings.Contains(selector.confirmLabels[0], "Sign out of ChatGPT?") ||
		!strings.Contains(selector.confirmLabels[0], "This removes the login saved on this machine.") ||
		!strings.Contains(selector.confirmLabels[0], "The models it added stay, but cannot call until you sign in again.") {
		t.Fatalf("sign-out confirmation = %#v", selector.confirmLabels[0])
	}
	if !strings.HasPrefix(selector.selectLabels[1], "Connect a model") {
		t.Fatalf("the page after the sign-out = %#v, want the list of sign-ins", selector.selectLabels[1])
	}
	if opts.Provider != "" {
		t.Fatalf("options = %+v, want nothing written by a sign-out", opts)
	}
	// The cached answers about the sign-in were dropped with it: the list of
	// sign-ins asked the vendor again (the account page's probe, then the
	// list's).
	if sub.probeCalls != 2 {
		t.Fatalf("probe calls = %d, want the cache cleared and the list re-probed", sub.probeCalls)
	}
}

// A declined confirmation keeps the login: the page asks again rather than
// taking the refusal as a way out of the wizard.
func TestAccountPageSignOutDeclinedKeepsTheLogin(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	selector := &fakeSelector{confirms: []bool{false}, selects: []string{accountSignOut}}
	_, _, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	if sub.logoutCalls != 0 {
		t.Fatalf("logouts = %d, a declined confirmation must remove nothing", sub.logoutCalls)
	}
	if !strings.HasPrefix(selector.selectLabels[1], "ChatGPT\nSigned in as dev@example.test.") {
		t.Fatalf("the page after the decline = %#v, want the account page asking again", selector.selectLabels[1])
	}
}

// Switching to another account runs the sign-in flow again — its own
// confirmation included — and the models the wizard then offers are the new
// login's listing, not the old one's.
func TestAccountPageSwitchAccountRunsTheFlowAgain(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "old@example.test"}
	sub.offersFn = func(int) ([]subscription.Offer, error) {
		return []subscription.Offer{{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-switched",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
		}}, nil
	}
	browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{accountSwitch, "gpt-switched", subagentsNo}}
	opts, ok, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 1 {
		t.Fatalf("sign-ins = %d, want the switch to run the flow", sub.startCalls)
	}
	if opts.Model != "gpt-switched" {
		t.Fatalf("model = %q, want the new login's listing", opts.Model)
	}
	if !strings.Contains(selector.confirmLabels[0], "Sign in with ChatGPT") {
		t.Fatalf("sign-in confirmation = %#v, want the flow's own question", selector.confirmLabels[0])
	}
}

// A sign-in the environment provides is named, and it offers one way on: no
// sign-out (the environment, not this store, holds the login) and no second
// account either — the variable is what authenticates the requests, so a stored
// login signed in here would be one nothing uses.
func TestAccountPageEnvKeyOffersOnlyContinue(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "OPENCODE_API_KEY", EnvKey: true}
	selector := &fakeSelector{selects: []string{accountContinue, "glm-5.3", "high", subagentsNo}}
	opts, ok, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "glm-5.3" {
		t.Fatalf("model = %q", opts.Model)
	}
	if !strings.HasPrefix(selector.selectLabels[0], "OpenCode\nSigned in with OPENCODE_API_KEY from the environment.") {
		t.Fatalf("account page title = %#v", selector.selectLabels[0])
	}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{accountContinue}) {
		t.Fatalf("account page options = %#v, want the only way on", got)
	}
}

// A subscription that implements neither optional capability degrades exactly
// as far as its state: the row stays plain, and the account page offers the two
// ways forward with no sign-out.
func TestAccountPageWithoutTheCapabilitiesOffersNoSignOut(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	wrapped := accountlessSubscription{sub}
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	cfg := setupTestConfig(t, selector)
	withSubscriptions(t, wrapped)
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(wrapped))
	setup.page = setupPageAccount
	opts, ok, err := setup.run()
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "gpt-future" {
		t.Fatalf("model = %q", opts.Model)
	}
	if !strings.HasPrefix(selector.selectLabels[0], "ChatGPT\nThis sign-in stands; no account name is stored.") {
		t.Fatalf("account page title = %#v", selector.selectLabels[0])
	}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{accountContinue, accountSwitch}) {
		t.Fatalf("account page options = %#v, want no sign-out without the capability", got)
	}
}

// A shared credential file is named in the confirmation: signing out here signs
// the Codex CLI out too, and the person decides knowing it.
func TestAccountPageSharedCredentialNamesTheFile(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test", SharedPath: "/Users/dev/.codex/auth.json"}
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{accountSignOut}}
	_, _, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	if sub.logoutCalls != 1 {
		t.Fatalf("logouts = %d, want one", sub.logoutCalls)
	}
	if !strings.Contains(selector.confirmLabels[0], "/Users/dev/.codex/auth.json") ||
		!strings.Contains(selector.confirmLabels[0], "It is the same file the Codex CLI signs in with (/Users/dev/.codex/auth.json), so the Codex CLI is signed out too.") {
		t.Fatalf("sign-out confirmation = %#v, want the shared file named", selector.confirmLabels[0])
	}
}

// An external source answers the sign-out honestly: the stored login was
// removed, the cache about it was dropped, the person is told what will sign
// the machine in again — and the wizard stays on its feet.
func TestAccountPageExternalLoginExplains(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	sub.logoutErr = fmt.Errorf("unset QODER_PERSONAL_ACCESS_TOKEN: %w", subscription.ErrExternalLogin)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{accountSignOut}}
	var reported strings.Builder
	cfg := setupTestConfig(t, selector)
	cfg.Output = &reported
	_, _, err := runAccountPageSetup(t, cfg, sub)
	if err != nil {
		t.Fatalf("an external sign-out must not fail the wizard: %v", err)
	}
	if sub.logoutCalls != 1 {
		t.Fatalf("logouts = %d, want one", sub.logoutCalls)
	}
	if !strings.Contains(reported.String(), "The saved login was removed.") ||
		!strings.Contains(reported.String(), "QODER_PERSONAL_ACCESS_TOKEN") {
		t.Fatalf("status = %q, want the external source explained", reported.String())
	}
	// The cached answers were dropped with the stored login, and the account
	// page asked again rather than ending the wizard.
	if sub.probeCalls != 2 {
		t.Fatalf("probe calls = %d, want the cache cleared and the state re-read", sub.probeCalls)
	}
	if !strings.HasPrefix(selector.selectLabels[1], "ChatGPT\n") {
		t.Fatalf("the page after the external sign-out = %#v, want the account page asking again", selector.selectLabels[1])
	}
}

// The sign-in row and the API-key group row are both called "Volcengine Ark".
// Coming back from the sign-in must land on the sign-in row, not on the later
// row that shares its label.
func TestProviderPageComesBackToTheSubscriptionRow(t *testing.T) {
	sub := volcengineLike()
	withSubscriptions(t, sub)
	selector := &indexSelector{fakeSelector: &fakeSelector{}}
	setup := newLLMSetup(PromptConfig{Selector: selector, Output: io.Discard, Home: t.TempDir()})

	subRow, keyRow := -1, -1
	for i, row := range setup.providerRows() {
		if row.choice.Subscription == sub.ID() {
			subRow = i
		}
		if row.group != nil && row.item.Label == sub.label {
			keyRow = i
		}
	}
	if subRow < 0 || keyRow < 0 || subRow == keyRow {
		t.Fatalf("the page no longer holds two Volcengine Ark rows: sign-in=%d key=%d", subRow, keyRow)
	}

	selector.answers = []int{subRow, -1}
	if _, err := setup.pickProvider(); err != nil {
		t.Fatalf("pick the sign-in row: %v", err)
	}
	if setup.choice.Subscription != sub.ID() {
		t.Fatalf("choice = %+v, want the %s sign-in", setup.choice, sub.ID())
	}
	if _, err := setup.pickProvider(); err != nil {
		t.Fatalf("come back: %v", err)
	}
	if len(selector.defaults) != 2 || selector.defaults[1] != subRow {
		t.Fatalf("the page reopened on row %v, want the sign-in row %d", selector.defaults, subRow)
	}
}

// The other direction: a key endpoint's row is the group row, and coming back
// must not be pulled onto the sign-in row by the shared label.
func TestProviderPageComesBackToTheAPIKeyRow(t *testing.T) {
	sub := volcengineLike()
	withSubscriptions(t, sub)
	selector := &indexSelector{fakeSelector: &fakeSelector{}}
	setup := newLLMSetup(PromptConfig{Selector: selector, Output: io.Discard, Home: t.TempDir()})

	keyRow := -1
	for i, row := range setup.providerRows() {
		if row.group != nil && row.item.Label == sub.label {
			keyRow = i
		}
	}
	if keyRow < 0 {
		t.Fatalf("no API-key group row for %s", sub.label)
	}

	selector.answers = []int{keyRow, 0, -1}
	if _, err := setup.pickProvider(); err != nil {
		t.Fatalf("pick the key group: %v", err)
	}
	if setup.choice.Provider != sub.ID() || setup.choice.Subscription != "" {
		t.Fatalf("choice = %+v, want a %s key endpoint", setup.choice, sub.ID())
	}
	if _, err := setup.pickProvider(); err != nil {
		t.Fatalf("come back: %v", err)
	}
	if len(selector.defaults) != 3 || selector.defaults[2] != keyRow {
		t.Fatalf("the page reopened on row %v, want the API-key group row %d", selector.defaults, keyRow)
	}
}

// A saved sign-in that can list its models IS the finished sign-in: no
// confirmation panel, no browser, and the offers page opens directly.
func TestConfigureSubscriptionReusesTheSavedSignIn(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	opened := browserMachine(t)
	selector := &fakeSelector{selects: []string{"gpt-future", subagentsNo}}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d; a usable saved login must not sign in again", sub.startCalls)
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v, want no browser for a saved login", *opened)
	}
	if selector.confirmIdx != 0 {
		t.Fatalf("%d confirmation panels appeared, want none", selector.confirmIdx)
	}
	if opts.Model != "gpt-future" {
		t.Fatalf("model = %q, want the row the offers page opened on", opts.Model)
	}
}

// No login on this machine means the flow runs: the confirmation first, then the
// browser.
func TestConfigureSubscriptionMissingLoginRunsTheFlow(t *testing.T) {
	sub := chatGPTLike()
	opened := browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{"gpt-future", subagentsNo}}
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 1 || len(*opened) != 1 {
		t.Fatalf("starts = %d opened %v, want exactly one of each", sub.startCalls, *opened)
	}
	if !strings.Contains(selector.confirmLabels[0], "Sign in with ChatGPT") ||
		!strings.Contains(selector.confirmLabels[0], "opens your browser to sign in") {
		t.Fatalf("sign-in prompt = %q", selector.confirmLabels[0])
	}
}

// Declining the confirmation never starts a sign-in.
func TestConfigureSubscriptionDeclinedNeverSignsIn(t *testing.T) {
	sub := chatGPTLike()
	opened := browserMachine(t)
	selector := &fakeSelector{confirms: []bool{false}}
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil {
		t.Fatalf("configure err=%v", err)
	}
	if ok {
		t.Fatal("the setup saved after the sign-in was declined")
	}
	if sub.startCalls != 0 || len(*opened) != 0 {
		t.Fatalf("starts = %d opened %v, want nothing started", sub.startCalls, *opened)
	}
}

// A dead login starts on the account page, whose sign-in-again is the flow that
// restores what the refresh token lost — and the login it completes makes the
// next probe usable, so the wizard goes on to the models.
func TestConfigureSubscriptionDeadLoginRunsTheFlow(t *testing.T) {
	sub := chatGPTLike()
	sub.checkFn = func(call int) turn.SignInCheck {
		if call == 1 {
			return turn.SignInCheck{State: turn.SignInDead, Err: errors.New("ChatGPT login expired; sign in again")}
		}
		return turn.SignInCheck{State: turn.SignInUsable}
	}
	browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true}, selects: []string{"Sign in again", "gpt-future", subagentsNo}}
	if _, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 1 {
		t.Fatalf("sign-ins = %d, want the flow to run", sub.startCalls)
	}
	// The account page is where the dead login is answered: its title says the
	// sign-in no longer works, and its first option is to sign in again.
	if !strings.HasPrefix(selector.selectLabels[0], "ChatGPT\nThis sign-in no longer works; sign in again or sign out.") {
		t.Fatalf("account page title = %#v, want the dead-login wording", selector.selectLabels[0])
	}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"Sign in again", "Sign out"}) {
		t.Fatalf("account page options = %#v, want sign in again and sign out", got)
	}
}

// A listing that failed never pushes a working login back through a browser: the
// retry reuses the saved login, and declining it aborts with an actionable error
// and nothing written.
func TestConfigureSubscriptionUnreachableKeepsSavedLogin(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUnreachable, Err: errors.New("resolve client version: registry unreachable")}
	sub.offersFn = func(int) ([]subscription.Offer, error) {
		return nil, errors.New("fetch ChatGPT models: connection refused")
	}
	opened := browserMachine(t)
	selector := &fakeSelector{confirms: []bool{false}, failUnexpectedSelect: true}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err == nil || ok {
		t.Fatalf("err=%v ok=%t, want the declined retry to abort", err, ok)
	}
	if !strings.Contains(err.Error(), "could not be fetched") {
		t.Fatalf("err = %v, want the actionable fetch failure", err)
	}
	if sub.startCalls != 0 || len(*opened) != 0 {
		t.Fatalf("starts = %d opened %v, an unreachable listing must not sign in", sub.startCalls, *opened)
	}
	if selector.confirmIdx != 1 {
		t.Fatalf("confirmations = %d, want only the retry panel", selector.confirmIdx)
	}
	if opts.Provider != "" {
		t.Fatalf("options = %+v, want none written", opts)
	}
	if len(sub.provisioned) != 0 {
		t.Fatalf("provisioned %+v, want nothing written", sub.provisioned)
	}
}

// Accepting the retry refetches on the saved login — no second sign-in — and the
// flow then continues with the fresh listing.
func TestConfigureSubscriptionFetchRetrySkipsRelogin(t *testing.T) {
	sub := chatGPTLike()
	first := chatGPTLike()
	sub.offersFn = func(call int) ([]subscription.Offer, error) {
		if call == 1 {
			return nil, errors.New("fetch ChatGPT models: http 429: slow down")
		}
		return first.offers, nil
	}
	browserMachine(t)
	selector := &fakeSelector{confirms: []bool{true, true}, selects: []string{"gpt-future", subagentsNo}}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startCalls != 1 {
		t.Fatalf("sign-ins = %d, want the retry to reuse the saved login", sub.startCalls)
	}
	if sub.offerCalls != 2 {
		t.Fatalf("listing calls = %d, want exactly one retry", sub.offerCalls)
	}
	if opts.Model != "gpt-future" {
		t.Fatalf("model = %q", opts.Model)
	}
}

// A terminal with no browser of its own cannot finish a loopback callback, so it
// takes the flow that pastes the address back, opens nothing, and hands the
// address to the flow.
func TestConfigureSubscriptionPastesTheCallbackWhenHeadless(t *testing.T) {
	sub := chatGPTLike()
	opened := headlessMachine(t)
	const pasted = "http://127.0.0.1:54623/auth/callback?code=abc"
	selector := &fakeSelector{confirms: []bool{true}, inputs: []string{pasted}, selects: []string{"gpt-future", subagentsNo}}
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startedFlow != subscription.FlowPasteCallback {
		t.Fatalf("flow = %q, want the paste flow on a headless machine", sub.startedFlow)
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v, want no browser on a headless machine", *opened)
	}
	if len(sub.login.submitted) != 1 || sub.login.submitted[0] != pasted {
		t.Fatalf("pasted %v, want the address handed to the flow", sub.login.submitted)
	}
}

// A rejected paste leaves the sign-in running: the person who pasted it tries
// again.
func TestConfigureSubscriptionRejectedPasteTriesAgain(t *testing.T) {
	sub := chatGPTLike()
	headlessMachine(t)
	sub.login.submitErr = errors.New("that address did not belong to this sign-in")
	selector := &fakeSelector{
		confirms: []bool{true},
		inputs:   []string{"http://localhost/wrong", "http://127.0.0.1:54623/auth/callback?code=abc"},
		selects:  []string{"gpt-future", subagentsNo},
	}
	if _, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if len(sub.login.submitted) != 2 {
		t.Fatalf("submitted %v, want the rejected address and the corrected one", sub.login.submitted)
	}
}

// The device code is the whole page: the address to open and the code to confirm,
// and on a machine with a browser the flow opens that address — a device flow is
// no exception, and Volcengine's page carries the code already filled in.
func TestConfigureSubscriptionDeviceFlowShowsTheCode(t *testing.T) {
	sub := openCodeLike()
	opened := browserMachine(t)
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{confirms: []bool{true}, selects: []string{"glm-5.3", "high", subagentsNo}})
	cfg.Output = out
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startedFlow != subscription.FlowDeviceCode {
		t.Fatalf("flow = %q", sub.startedFlow)
	}
	if len(*opened) != 1 || (*opened)[0] != "https://opencode.ai/auth" {
		t.Fatalf("opened %v, want the address the page shows", *opened)
	}
	for _, want := range []string{
		"Open https://opencode.ai/auth and enter this code.",
		"QK7M-2PLX",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("sign-in page = %q, want it to carry %q", out.String(), want)
		}
	}
	if opts.Provider != "opencode-go" || opts.BaseURL != opencode.ProviderBaseURL("opencode-go") || opts.APIKey != "" {
		t.Fatalf("options = %+v", opts)
	}
}

// A plan whose key nobody can fetch asks for it on a masked page — naming the
// console it is copied from — and writes the rows only once it has one: the key
// reaches the write and is never repeated on the page (plan 281).
func TestConfigureSubscriptionAsksForTheKeyAPlanCannotFetch(t *testing.T) {
	sub := volcengineLike()
	const pasted = "ark-pasted-placeholder-key"
	out := &bytes.Buffer{}
	selector := &fakeSelector{
		confirms: []bool{true},
		inputs:   []string{pasted},
		selects:  []string{"doubao-seed-2.1-pro", subagentsNo},
	}
	cfg := setupTestConfig(t, selector)
	cfg.Output = out
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startedFlow != subscription.FlowDeviceCode {
		t.Fatalf("flow = %q, want the console's device code", sub.startedFlow)
	}
	if len(sub.provisioned) != 2 {
		t.Fatalf("writes = %d, want the refused one and the retry", len(sub.provisioned))
	}
	if sub.options[0].Key != "" {
		t.Fatalf("first write carried key %q, want none", sub.options[0].Key)
	}
	if sub.options[1].Key != pasted {
		t.Fatalf("retry carried key %q, want the pasted one", sub.options[1].Key)
	}
	labels := strings.Join(selector.inputLabels, "\n")
	if !strings.Contains(labels, "Paste the Coding Plan API key") {
		t.Fatalf("key page = %q, want it to name the plan", labels)
	}
	if !strings.Contains(labels, "https://console.volcengine.com/ark") {
		t.Fatalf("key page = %q, want the console it is copied from", labels)
	}
	if strings.Contains(out.String(), pasted) {
		t.Fatalf("output = %q, must never repeat the key", out.String())
	}
	if opts.Provider != "volcengine" {
		t.Fatalf("options = %+v", opts)
	}
}

// The wizard's answers are saved by the call the surface makes next: the rows
// are already written with the pasted key, and the options carry none of their
// own. Asking the save for a key the wizard never had refused a completed
// sign-in after every row had been stored (Volcengine's Coding Plan), so the
// whole ride — wizard, write, save — is one test.
func TestVolcengineSubscriptionSetupSavesThroughExecute(t *testing.T) {
	t.Cleanup(process.ResetResolve)
	// The process installs the registry's plan tables when it adopts a
	// configuration at startup; this test binary runs no startup, and the
	// catalog it installs is models.json, which has no volcengine rows. The
	// save's provider check reads that layer, so it is installed here.
	llm.SetBuiltinModels("volcengine", []llm.Model{{ID: "doubao-seed-2.1-pro"}})
	t.Cleanup(func() { llm.SetBuiltinModels("volcengine", nil) })
	sub := volcengineLike()
	const pasted = "ark-pasted-placeholder-key"
	selector := &fakeSelector{
		confirms: []bool{true},
		inputs:   []string{pasted},
		selects:  []string{"doubao-seed-2.1-pro", subagentsNo},
	}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	// What runConnect calls the moment the wizard returns.
	rt := process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	rep, err := process.Execute(rt, opts)
	if err != nil {
		t.Fatalf("Execute after the wizard: %v", err)
	}
	if rep.Provider != "volcengine" || rep.ModelID == "" {
		t.Fatalf("report = %+v, want the model the sign-in unlocked", rep)
	}
	// The save keeps the key the write stored instead of demanding another.
	db, err := process.StateDB(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	row, err := (&state.LLMModelStore{DB: db}).Get(context.Background(), rep.ModelID)
	if err != nil {
		t.Fatalf("read the saved row: %v", err)
	}
	if row.APIKey != pasted {
		t.Fatalf("row key = %q, want the pasted one kept", row.APIKey)
	}
}

// Every sign-in call reads the same environment the write does, database
// included: a subscription's credential is a database row, so a probe without it
// would answer "not signed in" on a machine that is.
func TestSignInEnvCarriesTheStateDatabase(t *testing.T) {
	setup := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	t.Cleanup(setup.closeState)
	env, err := setup.subscriptionEnv()
	if err != nil {
		t.Fatalf("subscriptionEnv: %v", err)
	}
	if env.DB == nil || env.Home == "" {
		t.Fatalf("subscriptionEnv = %+v, want a home and a database", env)
	}
	signIn := setup.signInEnv()
	if signIn.DB != env.DB || signIn.Home != env.Home {
		t.Fatalf("signInEnv = %+v, want the write's own environment", signIn)
	}
}

// A sign-in that unlocks no model says so instead of saving nothing silently.
func TestConfigureSubscriptionWithoutModelsSaysSo(t *testing.T) {
	sub := chatGPTLike()
	sub.offers = nil
	browserMachine(t)
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, &fakeSelector{confirms: []bool{true}}), sub)
	if err == nil || ok {
		t.Fatalf("err=%v ok=%t, want the empty listing refused", err, ok)
	}
	if !strings.Contains(err.Error(), "offers no models to add right now") {
		t.Fatalf("err = %v", err)
	}
}

// A sign-in that can explain an empty listing — the account holds no plan it
// serves, every model's quota is spent — says why in its own sentence, not in
// the surface's generic wording.
func TestConfigureSubscriptionWithoutModelsShowsTheSubscriptionsReason(t *testing.T) {
	sub := chatGPTLike()
	sub.offers = nil
	sub.offersNoteEn = "This account holds no active Start Plan; sign in with another account"
	browserMachine(t)
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, &fakeSelector{confirms: []bool{true}}), sub)
	if err == nil || ok {
		t.Fatalf("err=%v ok=%t, want the empty listing refused", err, ok)
	}
	if !strings.Contains(err.Error(), sub.offersNoteEn) {
		t.Fatalf("err = %v, want the subscription's own reason", err)
	}
	if strings.Contains(err.Error(), "offers no models to add right now") {
		t.Fatalf("err = %v, want the reason instead of the generic wording", err)
	}
}

// A refused write shows the registry's own sentence on the page and writes
// nothing; the user can then choose again. The write happens on the review's
// save, after the confirmation, and a refusal returns to the model list with the
// login and the listing kept (plan 311).
func TestConfigureSubscriptionProvisionFailureKeepsThePage(t *testing.T) {
	sub := chatGPTLike()
	sub.provisionFn = func(call int) error {
		if call == 1 {
			return subscription.ErrNoKey
		}
		return nil
	}
	browserMachine(t)
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{
		confirms: []bool{true},
		selects: []string{
			"gpt-future", subagentsNo,
			"gpt-second", subagentsNo,
		},
	})
	cfg.Output = out
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if len(sub.provisioned) != 2 {
		t.Fatalf("provision calls = %d, want the second attempt after the refusal", len(sub.provisioned))
	}
	if !strings.Contains(out.String(), subscription.ErrNoKey.Error()) {
		t.Fatalf("page = %q, want the registry's sentence", out.String())
	}
	if opts.Model != "gpt-second" {
		t.Fatalf("model = %q, want the model chosen on the second attempt", opts.Model)
	}
	if sub.startCalls != 1 {
		t.Fatalf("sign-ins = %d, a refused write must not sign in again", sub.startCalls)
	}
}

// connectProgressSelector is a fakeSelector whose ConnectProgress delegates to a
// real rawSelector wired to a renderer, so a test can prove both that the line is
// installed through the production path and that it is taken off the screen at
// the end.
type connectProgressSelector struct {
	*fakeSelector
	raw *rawSelector

	installs int
	stage    func() string
	ended    bool
}

func (s *connectProgressSelector) ConnectProgress(stage func() string) func() {
	s.installs++
	s.stage = stage
	rawEnd := s.raw.ConnectProgress(stage)
	return func() {
		s.ended = true
		rawEnd()
	}
}

// The sign-in installs one live line, and it is gone once the flow returns —
// including its renderer-side source, so no orphaned row keeps counting.
func TestSignInShowsALiveProgressLine(t *testing.T) {
	sub := openCodeLike()
	browserMachine(t)
	renderer := NewRenderer(nil, nil)
	sel := &connectProgressSelector{
		fakeSelector: &fakeSelector{confirms: []bool{true}, selects: []string{"glm-5.3", "high", subagentsNo}},
		raw:          newRawSelector(nil, renderer),
	}
	cfg := setupTestConfig(t, sel)
	if _, ok, err := runSubscriptionSetup(t, cfg, sub); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sel.installs != 1 {
		t.Fatalf("ConnectProgress installs = %d, want exactly one line for the whole sign-in", sel.installs)
	}
	if text := sel.stage(); !strings.Contains(text, "Waiting for you to confirm the code in OpenCode") {
		t.Fatalf("live line = %q", text)
	}
	if !sel.ended {
		t.Fatal("the live line was never ended after the sign-in")
	}
	if renderer.TransientStatusSourceLive(transientSourceConnect) {
		t.Fatal("the connect source outlived its line: the row would keep counting on screen")
	}
}

// stubLLMProbe replaces the connection test: each call answers the next scripted
// error, and a call past the script succeeds.
func stubLLMProbe(t *testing.T, errs ...error) *int {
	t.Helper()
	calls := 0
	previous := probeLLMModel
	probeLLMModel = func(context.Context, process.LLMModelInput) error {
		calls++
		if calls <= len(errs) {
			return errs[calls-1]
		}
		return nil
	}
	t.Cleanup(func() { probeLLMModel = previous })
	return &calls
}

// stubProviderModels replaces the live model list (plan 434): each call records
// the input it was asked with, and every call answers the same scripted ids —
// or the scripted error, which is what a refusing provider looks like.
func stubProviderModels(t *testing.T, ids []string, err error) *[]process.LLMModelInput {
	t.Helper()
	calls := []process.LLMModelInput{}
	previous := listProviderModels
	listProviderModels = func(_ context.Context, in process.LLMModelInput) ([]string, error) {
		calls = append(calls, in)
		if err != nil {
			return nil, err
		}
		return append([]string(nil), ids...), nil
	}
	t.Cleanup(func() { listProviderModels = previous })
	return &calls
}

// customAnswers is one pass through the custom form: the address, the protocol,
// the typed request path (when the protocol row is «Enter a request path»), the
// key and the model name.
type customAnswers struct {
	baseURL         string
	protocol        string
	protocolPath    string
	key             string
	model           string
	catalogProvider string
}

// The custom form asks for the address, the protocol, the key and the model name,
// and saves the model it describes: provider custom, the protocol's own path, and
// the name sent verbatim.
func TestCustomModelFlowSavesTheProviderItDescribes(t *testing.T) {
	useSetupTestCatalog(t)
	probes := stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{3, 4}}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-custom",
		model:    "gpt-4o-vendor",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if *probes != 0 {
		t.Fatalf("probes = %d, want the declined test to send nothing", *probes)
	}
	if opts.Provider != appcfg.CustomProvider || opts.Model != "gpt-4o-vendor" || opts.APIKey != "sk-custom" {
		t.Fatalf("options = %+v", opts)
	}
	if opts.BaseURL != "https://api.example.com/v1" || opts.APIPath != appcfg.APIPathChatCompletions || opts.URLVerbatim {
		t.Fatalf("endpoint = %+v", opts)
	}
	if !reflect.DeepEqual(opts.CapEfforts, []string{"medium", "high"}) {
		t.Fatalf("levels = %#v (pages: %v)", opts.CapEfforts, selector.multiLabels)
	}
	// The key page names where the requests go before the key is typed, and says
	// only the fact that matters here.
	keyPage := selector.inputLabels[1]
	if !strings.Contains(keyPage, "Requests go to https://api.example.com/v1/chat/completions") ||
		!strings.Contains(keyPage, "Saved on this machine only.") {
		t.Fatalf("key page = %q", keyPage)
	}
	// The review lists what the row will be, provider and protocol included.
	facts := map[string]string{}
	for _, fact := range selector.reviewFacts[0] {
		facts[fact.Label] = fact.Value
	}
	want := map[string]string{
		"Provider":                  appcfg.CustomProvider,
		"Model":                     "gpt-4o-vendor",
		"Protocol":                  "OpenAI Chat Completions",
		"Endpoint":                  "https://api.example.com/v1/chat/completions",
		"Supported thinking levels": "medium, high",
		// The level page opens on the level nearest to medium and the fake
		// answers with its default, so that is what the row is configured with.
		"Default reasoning effort": "medium",
	}
	for label, value := range want {
		if facts[label] != value {
			t.Fatalf("review %s = %q, want %q (all: %+v)", label, facts[label], value, facts)
		}
	}
	if !strings.HasPrefix(selector.reviewTitles[0], "Review\nCheck the details, then save.") {
		t.Fatalf("review title = %q", selector.reviewTitles[0])
	}
}

// 「自定义协议」 sends the request to the address as stored: the path only names
// the wire protocol, and the key page shows the address alone.
func TestCustomModelCustomProtocolSendsToTheURLAsIs(t *testing.T) {
	stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "http://127.0.0.1:8731/v1",
		protocol: "Custom protocol",
		key:      "sk-local",
		model:    "qwen3-coder",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if !opts.URLVerbatim || opts.APIPath != appcfg.APIPathChatCompletions {
		t.Fatalf("options = %+v, want the verbatim protocol", opts)
	}
	if got := selector.inputLabels[1]; !strings.Contains(got, "Requests go to http://127.0.0.1:8731/v1\n") {
		t.Fatalf("key page = %q, want the address alone", got)
	}
	facts := map[string]string{}
	for _, fact := range selector.reviewFacts[0] {
		facts[fact.Label] = fact.Value
	}
	if facts["Endpoint"] != "http://127.0.0.1:8731/v1" || facts["Protocol"] != "Custom protocol" {
		t.Fatalf("review = %+v", facts)
	}
	if facts["Supported thinking levels"] != "Not set" {
		t.Fatalf("review levels = %q, want Not set", facts["Supported thinking levels"])
	}
}

// A model a source already documents carries its own levels, so the form never
// asks for them.
func TestCustomModelKnownLevelsSkipTheQuestion(t *testing.T) {
	useSetupTestCatalog(t)
	stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.openai.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-known",
		model:    "openai/gpt-5.5",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	for _, label := range selector.multiLabels {
		if strings.HasPrefix(label, "Thinking levels this model supports") {
			t.Fatalf("multi-select pages = %v, want no thinking-levels page", selector.multiLabels)
		}
	}
	if len(opts.CapEfforts) != 0 {
		t.Fatalf("levels = %#v, want none written for a documented model", opts.CapEfforts)
	}
}

// useSetupCatalogWith installs one test catalog and puts the build's own back
// when the test ends, so a test can name the entries its case needs.
func useSetupCatalogWith(t *testing.T, raw string) {
	t.Helper()
	cat, err := llm.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse test catalog: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if embedded, err := llm.Parse(data); err == nil {
			t.Cleanup(func() { llm.SetGlobalCatalogForTest(embedded) })
		}
	}
}

// The custom form asks whose official data describes the model after the model
// name (owner 2026-11-16). The answer is optional, is saved on the row, and the
// review shows what it matched before anything is written.
func TestCustomModelFlowAsksForAnOptionalProvider(t *testing.T) {
	useSetupCatalogWith(t, `{
		"alibaba/qwen4-max-preview": {"id":"alibaba/qwen4-max-preview","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["low","high"]}],
			"limit":{"context":1000000,"output":262144}}
	}`)
	stubLLMProbe(t)

	// Empty answer: the page is there, and the row names no provider.
	blank := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}}
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(setupTestConfig(t, blank), customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-blank",
		model:    "qwen4-max-preview",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.CatalogProvider != "" {
		t.Fatalf("catalog provider = %q, want empty", opts.CatalogProvider)
	}
	if len(blank.inputLabels) != 6 {
		t.Fatalf("input pages = %v, want the address, the key, the model, the provider and the two token-limit Inputs", blank.inputLabels)
	}
	if !strings.HasPrefix(blank.inputLabels[3], "Model provider (optional)") {
		t.Fatalf("fourth input page = %q, want the optional provider", blank.inputLabels[3])
	}
	if !strings.Contains(blank.inputLabels[3], "Leave empty to match the model name alone.") {
		t.Fatalf("provider page = %q", blank.inputLabels[3])
	}
	if !strings.HasPrefix(blank.inputLabels[4], "Context window\n") || !strings.HasPrefix(blank.inputLabels[5], "Max output\n") {
		t.Fatalf("pages after the optional provider = %v, want Context window and Max output Inputs", blank.inputLabels[4:])
	}

	// A typed provider is saved as typed, and the review names the entry the
	// catalog matched.
	typed := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}}
	opts, ok, err = PromptMainLLMSetup(withCustomAnswers(setupTestConfig(t, typed), customAnswers{
		baseURL:         "https://api.example.com/v1",
		protocol:        "OpenAI Chat Completions",
		key:             "sk-typed",
		model:           "qwen4-max-preview",
		catalogProvider: "alibaba",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.CatalogProvider != "alibaba" {
		t.Fatalf("catalog provider = %q, want alibaba", opts.CatalogProvider)
	}
	facts := map[string]string{}
	for _, fact := range typed.reviewFacts[0] {
		facts[fact.Label] = fact.Value
	}
	if got := facts["Model data"]; got != "alibaba/qwen4-max-preview 1M window" {
		t.Fatalf("review Model data = %q, want the matched entry and its window (all: %+v)", got, facts)
	}
}

// A bare custom model a catalog entry names by its last segment carries that
// entry's levels, so the form does not ask for evidence it already has — even
// when the person left the optional provider empty. A model the catalog knows
// without levels gets the same silence: there is nothing to ask either way
// (owner 2026-12-05).
func TestCustomModelFlowSkipsTheLevelsPageWhenTheCatalogKnowsTheModel(t *testing.T) {
	useSetupCatalogWith(t, `{
		"alibaba/qwen4-max-preview": {"id":"alibaba/qwen4-max-preview","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["low","high"]}],
			"limit":{"context":1000000,"output":262144}},
		"alibaba/qwen4-nano": {"id":"alibaba/qwen4-nano","reasoning":true,
			"reasoning_options":[],
			"limit":{"context":1000000,"output":262144}}
	}`)
	stubLLMProbe(t)

	t.Run("a model the catalog documents with levels", func(t *testing.T) {
		selector := &fakeSelector{confirms: []bool{false}}
		if _, ok, err := PromptMainLLMSetup(withCustomAnswers(setupTestConfig(t, selector), customAnswers{
			baseURL:  "https://api.example.com/v1",
			protocol: "OpenAI Chat Completions",
			key:      "sk-known",
			model:    "qwen4-max-preview",
		})); err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		for _, label := range selector.multiLabels {
			if strings.HasPrefix(label, "Thinking levels this model supports") {
				t.Fatalf("multi-select pages = %v, want no thinking-levels page", selector.multiLabels)
			}
		}
	})

	t.Run("a model the catalog knows without levels", func(t *testing.T) {
		selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}}
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(setupTestConfig(t, selector), customAnswers{
			baseURL:         "https://api.example.com/v1",
			protocol:        "OpenAI Chat Completions",
			key:             "sk-known",
			model:           "qwen4-nano",
			catalogProvider: "alibaba",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		for _, label := range selector.multiLabels {
			if strings.HasPrefix(label, "Thinking levels this model supports") {
				t.Fatalf("multi-select pages = %v, want no thinking-levels page", selector.multiLabels)
			}
		}
		// The save still states the capability: no hand-ticked levels, no off
		// switch — the catalog's own empty answer.
		if len(opts.CapEfforts) != 0 {
			t.Fatalf("levels = %#v, want the catalog's empty answer", opts.CapEfforts)
		}
		if opts.CapReasoningOff == nil || *opts.CapReasoningOff {
			t.Fatalf("reasoning off = %v, want false", opts.CapReasoningOff)
		}
	})
}

// The levels page leads with none: a model that can run with thinking off says
// so by ticking it, and the tick saves as the off switch, never as a level
// (owner 2026-12-05).
func TestCustomModelLevelsPageLeadsWithNoneAndSavesTheOffSwitch(t *testing.T) {
	useSetupTestCatalog(t)
	stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{0, 1}}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-vendor",
		model:    "gpt-4o-vendor",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if got := selector.multiOptions[0]; len(got) == 0 || got[0] != "none" {
		t.Fatalf("levels page = %v, want none first", got)
	}
	if opts.CapReasoningOff == nil || !*opts.CapReasoningOff {
		t.Fatalf("reasoning off = %v, want the none tick", opts.CapReasoningOff)
	}
	if !reflect.DeepEqual(opts.CapEfforts, []string{"minimal"}) {
		t.Fatalf("levels = %#v, want the ticked levels without none", opts.CapEfforts)
	}
}

// The levels page offers a custom model only what the protocol it names can
// put on the wire: on Messages that is 关闭 and 低 to 致致, never 极低
// (owner 2026-12-06).
func TestCustomModelLevelsPageListsOnlyWhatTheProtocolCanSend(t *testing.T) {
	useSetupTestCatalog(t)
	stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{0}}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "Anthropic Messages",
		key:      "sk-vendor",
		model:    "gpt-4o-vendor",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if got := selector.multiOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("levels page = %v, want the six the Messages client sends", got)
	}
	if opts.CapReasoningOff == nil || !*opts.CapReasoningOff {
		t.Fatalf("reasoning off = %v, want the none tick", opts.CapReasoningOff)
	}
	if len(opts.CapEfforts) != 0 {
		t.Fatalf("levels = %#v, want no level beyond the off switch", opts.CapEfforts)
	}
}

// The review names the off switch apart from the levels: a model told only to
// turn thinking off shows "none" there, not the empty level list with
// ", none" glued onto it (plan 446).
func TestCustomModelReviewNamesTheOffSwitchAlone(t *testing.T) {
	useSetupTestCatalog(t)
	stubLLMProbe(t)
	selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{0}}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-vendor",
		model:    "gpt-4o-vendor",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	facts := map[string]string{}
	for _, fact := range selector.reviewFacts[0] {
		facts[fact.Label] = fact.Value
	}
	if got := facts["Supported thinking levels"]; got != "none" {
		t.Fatalf("review levels = %q, want none alone", got)
	}
	if opts.CapReasoningOff == nil || !*opts.CapReasoningOff {
		t.Fatalf("reasoning off = %v, want the none tick", opts.CapReasoningOff)
	}
	if len(opts.CapEfforts) != 0 {
		t.Fatalf("levels = %#v, want an empty list", opts.CapEfforts)
	}
}

// A built-in-table model is not a catalog hit (llm.Hit.CatalogHit): the
// default-effort page reads its row's hand-ticked levels, exactly as it does
// for a model nothing describes, while a catalog hit that declares no levels
// still answers with nothing (plan 446).
func TestEffortLevelsForBuiltinTableModelReadsTheRow(t *testing.T) {
	installEffortTestCatalog(t)
	llm.SetBuiltinModels("volcengine", []llm.Model{{ID: "doubao-seed-2.1-pro"}})
	t.Cleanup(func() { llm.SetBuiltinModels("volcengine", nil) })

	cfg := setupTestConfig(t, &fakeSelector{})
	seedEffortRow(t, cfg, process.LLMModelInput{
		Provider: "volcengine", Model: "doubao-seed-2.1-pro", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		APIKey: strPtrTUI("sk-ark"), CapEfforts: &[]string{"low", "high"},
	})
	setup := apiKeyEffortSetup(cfg, "volcengine", "doubao-seed-2.1-pro", "https://ark.cn-beijing.volces.com/api/v3")
	defer setup.closeState()
	levels := setup.effortLevelsFor(setup.effortTargetFor(), state.LLMModel{
		Provider: "volcengine", Model: "doubao-seed-2.1-pro",
		BaseURL:    "https://ark.cn-beijing.volces.com/api/v3",
		CapEfforts: []string{"low", "high"},
	}, true)
	if !reflect.DeepEqual(levels.Levels, []string{"low", "high"}) {
		t.Fatalf("levels = %#v, want the row's [low high]", levels.Levels)
	}

	// The control: a catalog hit that declares no levels gets no levels, found
	// row or not.
	quiet := apiKeyEffortSetup(cfg, "openai", "quiet-model", "https://api.openai.com/v1")
	defer quiet.closeState()
	if got := quiet.effortLevelsFor(quiet.effortTargetFor(), state.LLMModel{
		Provider: "openai", Model: "quiet-model", BaseURL: "https://api.openai.com/v1",
		CapEfforts: []string{"low", "high"},
	}, true); !got.empty() {
		t.Fatalf("quiet-model levels = %#v, want empty", got)
	}
}

// A sign-in whose rows read another provider's catalog entry — the MiniMax
// rows name minimax — asks the catalog about that entry. Its listing carries
// no thinking levels, so the row's own provider pair would answer from
// whatever that key happens to be (a home models.json row for it, or the first
// id in sorted order sharing the model name), which is not the entry the row
// reads at runtime.
func TestSubscriptionEffortReadsTheCatalogProviderTheSignInNames(t *testing.T) {
	useSetupCatalogWith(t, `{
		"minimax/MiniMax-M3.1-Flash": {"id":"minimax/MiniMax-M3.1-Flash","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["low","medium","high"]}],
			"limit":{"context":1000000,"output":512000}},
		"minimax-mcode/MiniMax-M3.1-Flash": {"id":"minimax-mcode/MiniMax-M3.1-Flash","reasoning":true,
			"limit":{"context":1000000,"output":512000}}
	}`)
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := subscriptionEffortSetup(t, cfg, subscription.Offer{
		Subscription: "minimax-mcode", Provider: "minimax-mcode", Model: "MiniMax-M3.1-Flash",
		BaseURL: "https://agent.minimax.io/mavis/api/v1/llm", APIPath: "/v1/messages",
		CatalogProvider: "minimax",
	})
	defer setup.closeState()

	levels := setup.effortLevelsFor(setup.effortTargetFor(), state.LLMModel{}, false)
	if !reflect.DeepEqual(levels.Levels, []string{"low", "medium", "high"}) {
		t.Fatalf("levels = %#v, want the entry the sign-in names", levels.Levels)
	}
	if !setup.offersEffortPage() {
		t.Fatal("a model with levels to pick must get the level page")
	}
}

// A model the catalog knows saves the catalog's own capability, over whatever
// an older row declared by hand: no levels of its own, and the off switch only
// when the catalog lists none (owner 2026-12-05).
func TestCustomModelKnownModelSavesTheCatalogsLevels(t *testing.T) {
	useSetupCatalogWith(t, `{
		"alibaba/qwen-off": {"id":"alibaba/qwen-off","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["none","low","high"]}],
			"limit":{"context":1000000,"output":262144}},
		"alibaba/qwen-plain": {"id":"alibaba/qwen-plain","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["low","high"]}],
			"limit":{"context":1000000,"output":262144}}
	}`)
	stubLLMProbe(t)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}
	for _, tc := range []struct {
		name    string
		model   string
		wantOff bool
	}{
		{"the catalog lists none", "qwen-off", true},
		{"the catalog lists no none", "qwen-plain", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No connection test; the save replaces the seeded row's key.
			cfg := setupTestConfig(t, &fakeSelector{confirms: []bool{false, true}, multiSelects: [][]int{{}}})
			// A row from the old rules carries hand-ticked levels and its own
			// off declaration, the opposite of what the catalog says now.
			seedEffortRow(t, cfg, process.LLMModelInput{
				Provider: "custom", Model: tc.model, BaseURL: "https://api.example.com/v1",
				APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-old"),
				CapEfforts: &[]string{"low", "medium"}, CapReasoningOff: boolPtrTUI(!tc.wantOff),
			})
			selector := cfg.Selector.(*fakeSelector)
			opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
				baseURL:         "https://api.example.com/v1",
				protocol:        "OpenAI Chat Completions",
				key:             "sk-new",
				model:           tc.model,
				catalogProvider: "alibaba",
			}))
			if err != nil || !ok {
				t.Fatalf("configure err=%v ok=%t", err, ok)
			}
			for _, label := range selector.multiLabels {
				if strings.HasPrefix(label, "Thinking levels this model supports") {
					t.Fatalf("multi-select pages = %v, want no thinking-levels page", selector.multiLabels)
				}
			}
			if len(opts.CapEfforts) != 0 {
				t.Fatalf("levels = %#v, want the catalog's empty answer", opts.CapEfforts)
			}
			if opts.CapReasoningOff == nil || *opts.CapReasoningOff != tc.wantOff {
				t.Fatalf("reasoning off = %v, want %t", opts.CapReasoningOff, tc.wantOff)
			}
			rep, err := process.Execute(rt(cfg), opts)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			row := readRow(t, cfg, rep.ModelID)
			if !reflect.DeepEqual(row.CapEfforts, []string{}) {
				t.Fatalf("cap_efforts = %#v, want the stale ticks cleared", row.CapEfforts)
			}
			if row.CapReasoningOff == nil || *row.CapReasoningOff != tc.wantOff {
				t.Fatalf("cap_reasoning_off = %v, want %t", row.CapReasoningOff, tc.wantOff)
			}
		})
	}
}

// The protocol's «Enter a request path» row asks for the path the client
// appends to the base URL: a vendor whose interface is its own gets its own
// route, typed, and the review names it (owner 2026-12-05).
func TestCustomModelTypedRequestPathIsAppendedToTheBaseURL(t *testing.T) {
	useSetupTestCatalog(t)
	stubLLMProbe(t)

	t.Run("a typed path is appended to the base URL", func(t *testing.T) {
		selector := &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}}
		cfg := setupTestConfig(t, selector)
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL:      "https://api.example.com/v1",
			protocol:     "Enter a request path",
			protocolPath: "/v1/run",
			key:          "sk-vendor",
			model:        "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.APIPath != "/v1/run" || opts.URLVerbatim {
			t.Fatalf("endpoint = %+v, want the typed path", opts)
		}
		options := selector.selectOptions[1]
		if len(options) == 0 || options[len(options)-1] != "Enter a request path" {
			t.Fatalf("protocol page = %v, want the typed-path row last", options)
		}
		facts := map[string]string{}
		for _, fact := range selector.reviewFacts[0] {
			facts[fact.Label] = fact.Value
		}
		if facts["Protocol"] != "/v1/run" || facts["Endpoint"] != "https://api.example.com/v1/v1/run" {
			t.Fatalf("review = %+v, want the typed path appended to the base URL", facts)
		}
	})

	t.Run("a path without its leading slash is asked again", func(t *testing.T) {
		selector := &fakeSelector{
			confirms:     []bool{false},
			multiSelects: [][]int{{}},
			selects:      []string{"Custom model", "Enter a request path"},
			inputs:       []string{"https://api.example.com/v1", "v1/run", "/v1/run", "sk-vendor", "gpt-4o-vendor", ""},
		}
		opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if got := strings.Count(strings.Join(selector.inputLabels, "\n"), "Request path"); got != 2 {
			t.Fatalf("request-path pages = %d, want the invalid answer asked again (%v)", got, selector.inputLabels)
		}
		if opts.APIPath != "/v1/run" || opts.URLVerbatim {
			t.Fatalf("endpoint = %+v, want the second answer", opts)
		}
	})
}

// withCustomAnswers scripts a custom run's answers onto a config, from the
// /connect first page: the provider list's «Custom model» row, then the
// protocol, the typed request path when the protocol row asks for one, the
// address, the key, the model name, and the optional provider whose official
// data describes it (an unanswered page takes "").
func withCustomAnswers(cfg PromptConfig, answers customAnswers) PromptConfig {
	selector := cfg.Selector.(*fakeSelector)
	inputs := []string{answers.baseURL}
	if answers.protocolPath != "" {
		inputs = append(inputs, answers.protocolPath)
	}
	inputs = append(inputs, answers.key, answers.model, answers.catalogProvider)
	selector.inputs = append(inputs, selector.inputs...)
	selector.selects = append([]string{"Custom model", answers.protocol}, selector.selects...)
	return cfg
}

// The connection test sends one real request before anything is saved: a failure
// says so in a short sentence, saves nothing, and goes back a page so the answer
// can be fixed.
func TestCustomModelTestConnectionFailureSavesNothing(t *testing.T) {
	stubLLMProbe(t, errors.New("the API key was refused"))
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{multiSelects: [][]int{{}}})
	cfg.Output = out
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-wrong",
		model:    "gpt-4o",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	for _, want := range []string{"Connection failed", "the API key was refused", "Nothing was saved."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report = %q, want it to carry %q", out.String(), want)
		}
	}
	if opts.Model != "gpt-4o" {
		t.Fatalf("options = %+v", opts)
	}
}

// A connection that answers says how long it took, once, and then the review
// follows.
func TestCustomModelTestConnectionSuccess(t *testing.T) {
	probes := stubLLMProbe(t)
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{multiSelects: [][]int{{}}})
	cfg.Output = out
	if _, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "Anthropic Messages",
		key:      "sk-good",
		model:    "claude-sonnet-4-6",
	})); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if *probes != 1 {
		t.Fatalf("probes = %d, want one", *probes)
	}
	// A selector with no panel gets the stage as text: the sentence that says
	// what is being waited for, written before the wait, then the answer.
	waiting, answered := strings.Index(out.String(), "Sending one short request to "), strings.Index(out.String(), "claude-sonnet-4-6 answered in")
	if waiting < 0 || answered < 0 || waiting > answered {
		t.Fatalf("report = %q, want the wait's sentence before the answering model and its time", out.String())
	}
}

// The connection report names the model readably too: a custom row whose
// catalog provider's listing names it says that name, not the wire id.
func TestConnectionNoteShowsTheReadableModelName(t *testing.T) {
	stubLLMProbe(t)
	llm.SetBuiltinModels("alibaba", []llm.Model{{ID: "qwen4-max-preview", Name: "Qwen4-Max"}})
	t.Cleanup(func() { llm.SetBuiltinModels("alibaba", nil) })
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{multiSelects: [][]int{{}}})
	cfg.Output = out
	if _, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:         "https://api.example.com/v1",
		protocol:        "OpenAI Chat Completions",
		key:             "sk-good",
		model:           "qwen4-max-preview",
		catalogProvider: "alibaba",
	})); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if !strings.Contains(out.String(), "Qwen4-Max answered in") {
		t.Fatalf("report = %q, want the readable model label", out.String())
	}
	if strings.Contains(out.String(), "qwen4-max-preview answered in") {
		t.Fatalf("report = %q, must not name the raw wire id", out.String())
	}
	facts := map[string]string{}
	for _, fact := range cfg.Selector.(*fakeSelector).reviewFacts[0] {
		facts[fact.Label] = fact.Value
	}
	if facts["Model"] != "Qwen4-Max" {
		t.Fatalf("review Model = %q, want the readable model name (all: %+v)", facts["Model"], facts)
	}
}

// The default effort page every /connect flow passes names the model the way
// the footer does, never the raw wire id a subscription stores.
func TestConnectEffortPageShowsTheReadableModelName(t *testing.T) {
	installEffortTestCatalog(t)
	llm.SetBuiltinModels("qoqo", []llm.Model{{ID: "qmodel_latest", Name: "Qwen4-Max"}})
	t.Cleanup(func() { llm.SetBuiltinModels("qoqo", nil) })
	selector := &fakeSelector{selects: []string{"high"}}
	cfg := setupTestConfig(t, selector)
	setup := newLLMSetup(cfg)
	defer setup.closeState()
	setup.offers = []subscription.Offer{{
		Subscription: "qoqo", Provider: "qoqo", Model: "qmodel_latest",
		BaseURL: "https://openapi.qoder.sh",
		APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation",
		Efforts: []string{"low", "high"}, DefaultEffort: "high",
	}}
	setup.selectedOfferIdx = 0
	if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
		t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
	}
	if len(selector.selectLabels) == 0 || !strings.Contains(selector.selectLabels[0], "Choose the default for qoqo/Qwen4-Max.") {
		t.Fatalf("title = %q, want the readable model label", selector.selectLabels)
	}
	if strings.Contains(selector.selectLabels[0], "qmodel_latest") {
		t.Fatalf("title = %q, must not name the raw wire id", selector.selectLabels[0])
	}
}

// Saving an identity this install already holds asks before replacing its key —
// and answering no writes nothing and comes back to the review.
func TestSaveAsksBeforeReplacingAKey(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{
		confirms:     []bool{false, false, true}, // no test, decline, replace
		multiSelects: [][]int{{}},
		reviews:      []string{"Save", "Save"},
	})
	db, err := process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	store := &state.LLMModelStore{DB: db}
	existing, err := store.Create(context.Background(), state.LLMModel{
		Provider: appcfg.CustomProvider, Model: "gpt-4o", BaseURL: "https://api.example.com/v1",
		APIPath: appcfg.APIPathChatCompletions, APIKey: "sk-old",
	})
	if err != nil {
		t.Fatalf("seed the row: %v", err)
	}
	_ = db.Close()

	_, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-new",
		model:    "gpt-4o",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	selector := cfg.Selector.(*fakeSelector)
	if len(selector.confirmLabels) != 3 {
		t.Fatalf("confirmations = %v, want the test, the decline and the replacement", selector.confirmLabels)
	}
	if !strings.Contains(selector.confirmLabels[1], "already configured") ||
		!strings.Contains(selector.confirmLabels[1], "Replace its key?") {
		t.Fatalf("duplicate prompt = %q", selector.confirmLabels[1])
	}
	if len(selector.reviewFacts) != 2 {
		t.Fatalf("review pages = %d, want the page shown again after the decline", len(selector.reviewFacts))
	}

	// The row the install held was never touched by the setup: the write is the
	// caller's, and it only happens after the yes.
	db, err = process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("reopen state database: %v", err)
	}
	defer db.Close()
	row, found, err := (&state.LLMModelStore{DB: db}).FindByIdentity(context.Background(),
		appcfg.CustomProvider, "gpt-4o", "https://api.example.com/v1", appcfg.APIPathChatCompletions)
	if err != nil || !found {
		t.Fatalf("find the row: found=%t err=%v", found, err)
	}
	if row.ID != existing.ID || row.APIKey != "sk-old" {
		t.Fatalf("row = %+v, want the untouched one %q", row, existing.ID)
	}
}

// Other providers list their models from the shared catalog, with the typed ID
// appended by the prompt itself.
func TestCatalogModelOptionsComeFromTheSharedCatalog(t *testing.T) {
	useSetupTestCatalog(t)
	options := catalogModelOptions("anthropic")
	if len(options) != 2 {
		t.Fatalf("options = %#v", options)
	}
	if options[0].Label != "claude-haiku-lite" || options[0].Value != "claude-haiku-lite" {
		t.Fatalf("first option = %+v, want the exact id, id-sorted", options[0])
	}
	for _, option := range options {
		if option.Label == manualModelInput {
			t.Fatal("manual input belongs to the prompt, not the catalog list")
		}
	}
}

// Every model the catalog holds for the provider is listed: the picker's filter
// finds one among them, so nothing is left out to keep the list short.
func TestCatalogModelOptionsListTheWholeCatalog(t *testing.T) {
	raw := map[string]any{}
	for i := 0; i < 45; i++ {
		raw[fmt.Sprintf("openai/gpt-test-%02d", i)] = map[string]any{
			"name": fmt.Sprintf("GPT Test %02d", i), "reasoning": true,
			"limit": map[string]any{"context": 1000, "output": 100},
		}
	}
	blob, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := llm.Parse(blob)
	if err != nil {
		t.Fatal(err)
	}
	llm.SetGlobalCatalogForTest(cat)
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if embedded, err := llm.Parse(data); err == nil {
			t.Cleanup(func() { llm.SetGlobalCatalogForTest(embedded) })
		}
	}
	if got := len(catalogModelOptions("openai")); got != 45 {
		t.Fatalf("options = %d, want all 45", got)
	}
}

// installRepoCatalog points the shared catalog at the repository's own
// assets/models.json: the effort page a configured provider gets must be the
// one /model and the gateway read, not a fixture's idea of it.
func installRepoCatalog(t *testing.T) {
	t.Helper()
	data, err := llm.RepoModelsJSONForTest()
	if err != nil {
		t.Fatalf("read repo models.json: %v", err)
	}
	cat, err := llm.Parse(data)
	if err != nil {
		t.Fatalf("parse repo models.json: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() { llm.SetGlobalCatalogForTest(cat) })
}

// TestConfigureEffortPageUsesTheModelsLevels pins /connect to the same levels
// /model offers: the model's own catalog row, in the one picker order, opening on
// the level nearest to medium. No row stands for the provider deciding any more
// (owner 2026-12-03: 删掉 default/默认 这个档位选项), and a model with nothing to
// choose gets no page at all.
func TestConfigureEffortPageUsesTheModelsLevels(t *testing.T) {
	installRepoCatalog(t)
	for _, tc := range []struct {
		provider, model string
		baseURL         string
		want            []string
		cursor          string
	}{
		{
			provider: "openai", model: "gpt-5", baseURL: "https://api.openai.com/v1",
			want: []string{"minimal", "low", "medium", "high"}, cursor: "medium",
		},
		{
			provider: "openai", model: "gpt-5.5", baseURL: "https://api.openai.com/v1",
			// This row's catalog entry names "none", so the off switch is part
			// of the list — first, because it is the extreme of the same scale.
			want: []string{"none", "low", "medium", "high", "xhigh"}, cursor: "medium",
		},
		{
			provider: "zhipuai", model: "glm-5.3-flash", baseURL: "https://api.z.ai/api/paas/v4",
			// No medium on this scale, so the next level up is the nearest.
			want: []string{"low", "high", "max"}, cursor: "high",
		},
	} {
		t.Run(tc.provider+"/"+tc.model, func(t *testing.T) {
			cfg := setupTestConfig(t, &fakeSelector{})
			setup := apiKeyEffortSetup(cfg, tc.provider, tc.model, tc.baseURL)
			defer setup.closeState()
			if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
				t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
			}
			selector := cfg.Selector.(*fakeSelector)
			if len(selector.selectOptions) != 1 {
				t.Fatalf("pages = %#v, want one default-effort page", selector.selectOptions)
			}
			if !reflect.DeepEqual(selector.selectOptions[0], tc.want) {
				t.Fatalf("options = %#v, want %#v", selector.selectOptions[0], tc.want)
			}
			if got := selector.selectDefaults[0]; got != tc.cursor {
				t.Fatalf("cursor = %q, want the level nearest to medium", got)
			}
		})
	}

	// A toggle-only model and one the catalog does not describe have nothing to
	// list: no page, so the flow skips it and saves no level.
	for _, tc := range []struct {
		provider, model, baseURL string
	}{
		{provider: "zhipuai", model: "glm-4.5", baseURL: "https://api.z.ai/api/paas/v4"},
		{provider: "openai", model: "not-a-model", baseURL: "https://api.openai.com/v1"},
	} {
		t.Run("no page for "+tc.provider+"/"+tc.model, func(t *testing.T) {
			cfg := setupTestConfig(t, &fakeSelector{})
			setup := apiKeyEffortSetup(cfg, tc.provider, tc.model, tc.baseURL)
			defer setup.closeState()
			if setup.offersEffortPage() {
				t.Fatal("a model with no level must not open the default-effort page")
			}
			if slices.Contains(setup.flowPages(), setupPageEffort) {
				t.Fatalf("flowPages = %v, want no effort page", setup.flowPages())
			}
		})
	}
}

// providerGroupsBeforeTheRegistry is the API-key half of the list this screen
// offered while it kept its own copy of every provider, endpoint and label. It
// is the expectation for the generated list: generating must change nothing a
// person already sees, because the list is where they recognize their provider.
// Only the four providers owner added on 2026-11-07 may appear beyond it. The two
// sign-ins are not here: they are pkg/subscription's, and the first page lists
// them under their own group.
var providerGroupsBeforeTheRegistry = []providerGroup{
	{
		Label: "OpenAI",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "OpenAI",
			Label:           "OpenAI API key",
			Hint:            "GPT models via OpenAI API",
			Provider:        "openai",
			DefaultBaseURL:  "https://api.openai.com/v1",
			SupportsAPIPath: true,
			APIKeyLabel:     "OpenAI API key",
		}},
	},
	{
		Label: "Anthropic",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "Anthropic",
			Label:           "Anthropic API key",
			Hint:            "Claude models via Anthropic API",
			Provider:        "anthropic",
			DefaultBaseURL:  "https://api.anthropic.com",
			SupportsAPIPath: false,
			APIKeyLabel:     "Anthropic API key",
		}},
	},
	{
		Label: "Qwen Cloud",
		Hint:  "API key",
		Options: []providerChoice{
			{
				Group:           "Qwen Cloud",
				Label:           "Standard China",
				Hint:            "dashscope.aliyuncs.com",
				Provider:        "alibaba",
				DefaultBaseURL:  "https://dashscope.aliyuncs.com/compatible-mode/v1",
				SupportsAPIPath: true,
				APIKeyLabel:     "Qwen API key",
			},
			{
				Group:           "Qwen Cloud",
				Label:           "Standard Global",
				Hint:            "dashscope-intl.aliyuncs.com",
				Provider:        "alibaba",
				DefaultBaseURL:  "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
				SupportsAPIPath: true,
				APIKeyLabel:     "Qwen API key",
			},
			{
				Group:           "Qwen Cloud",
				Label:           "Coding Plan China",
				Hint:            "coding.dashscope.aliyuncs.com",
				Provider:        "alibaba",
				DefaultBaseURL:  "https://coding.dashscope.aliyuncs.com/v1",
				SupportsAPIPath: true,
				APIKeyLabel:     "Qwen API key",
			},
			{
				Group:           "Qwen Cloud",
				Label:           "Coding Plan Global",
				Hint:            "coding-intl.dashscope.aliyuncs.com",
				Provider:        "alibaba",
				DefaultBaseURL:  "https://coding-intl.dashscope.aliyuncs.com/v1",
				SupportsAPIPath: true,
				APIKeyLabel:     "Qwen API key",
			},
		},
	},
	{
		Label: "Google",
		Hint:  "Gemini API key",
		Options: []providerChoice{{
			Group:           "Google",
			Label:           "Google Gemini API key",
			Hint:            "Gemini via OpenAI-compatible endpoint",
			Provider:        "google",
			DefaultBaseURL:  "https://generativelanguage.googleapis.com/v1beta/openai",
			SupportsAPIPath: true,
			APIKeyLabel:     "Google Gemini API key",
		}},
	},
	{
		Label: "DeepSeek",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "DeepSeek",
			Label:           "DeepSeek API key",
			Hint:            "DeepSeek chat/reasoner models",
			Provider:        "deepseek",
			DefaultBaseURL:  "https://api.deepseek.com",
			SupportsAPIPath: true,
			APIKeyLabel:     "DeepSeek API key",
		}},
	},
	{
		Label: "xAI",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "xAI",
			Label:           "xAI API key",
			Hint:            "Grok via OpenAI-compatible endpoint",
			Provider:        "xai",
			DefaultBaseURL:  "https://api.x.ai/v1",
			SupportsAPIPath: true,
			APIKeyLabel:     "xAI API key",
		}},
	},
	{
		Label: "Mistral AI",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "Mistral AI",
			Label:           "Mistral API key",
			Hint:            "Mistral via OpenAI-compatible endpoint",
			Provider:        "mistral",
			DefaultBaseURL:  "https://api.mistral.ai/v1",
			SupportsAPIPath: true,
			APIKeyLabel:     "Mistral API key",
		}},
	},
	{
		Label: "Moonshot AI",
		Hint:  "Kimi API key",
		Options: []providerChoice{{
			Group:           "Moonshot AI",
			Label:           "Kimi API key",
			Hint:            "Moonshot/Kimi OpenAI-compatible endpoint",
			Provider:        "moonshotai",
			DefaultBaseURL:  "https://api.moonshot.ai/v1",
			SupportsAPIPath: true,
			APIKeyLabel:     "Moonshot API key",
		}},
	},
	{
		Label: "Z.AI",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "Z.AI",
			Label:           "Z.AI API key",
			Hint:            "GLM via OpenAI-compatible endpoint",
			Provider:        "zhipuai",
			DefaultBaseURL:  "https://api.z.ai/api/paas/v4",
			SupportsAPIPath: true,
			APIKeyLabel:     "Z.AI API key",
		}},
	},
	{
		Label: "MiniMax",
		Hint:  "API key",
		Options: []providerChoice{{
			Group:           "MiniMax",
			Label:           "MiniMax API key (Global)",
			Hint:            "api.minimax.io",
			Provider:        "minimax",
			DefaultBaseURL:  "https://api.minimax.io/anthropic",
			SupportsAPIPath: false,
			APIKeyLabel:     "MiniMax API key",
		}, {
			Group:           "MiniMax",
			Label:           "MiniMax API key (CN)",
			Hint:            "api.minimax.cn",
			Provider:        "minimax",
			DefaultBaseURL:  "https://api.minimax.cn/anthropic",
			SupportsAPIPath: false,
			APIKeyLabel:     "MiniMax API key",
		}},
	},
}

// TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList is the regression
// guard for the generated provider list: every group and choice a person sees
// today must come out identical, field by field. The only additions allowed are
// the providers owner added on 2026-11-07.
func TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList(t *testing.T) {
	old := providerGroupsBeforeTheRegistry
	if len(providerGroups) < len(old) {
		t.Fatalf("generated %d groups, the old list had %d", len(providerGroups), len(old))
	}
	for i, want := range old {
		got := providerGroups[i]
		if got.Label != want.Label || got.Hint != want.Hint {
			t.Fatalf("group %d header = %q/%q, want %q/%q", i, got.Label, got.Hint, want.Label, want.Hint)
		}
		if len(got.Options) < len(want.Options) {
			t.Fatalf("group %d offers %d choices, the old list had %d", i, len(got.Options), len(want.Options))
		}
		for j, wantChoice := range want.Options {
			if !reflect.DeepEqual(got.Options[j], wantChoice) {
				t.Fatalf("group %d choice %d differs from the list users know:\n got: %+v\nwant: %+v", i, j, got.Options[j], wantChoice)
			}
		}
		// A provider may gain endpoints (Z.AI's Coding Plan hosts, 2026-11-07;
		// plan 434's Anthropic-compatible and plan hosts, 2026-12-03); nothing
		// else may grow.
		grewByPlan434 := map[string]bool{
			"zhipuai": true, "alibaba": true, "moonshotai": true,
			"minimax": true, "tencent": true, "volcengine": true,
		}
		for _, extra := range got.Options[len(want.Options):] {
			if !grewByPlan434[extra.Provider] {
				t.Fatalf("group %d gained an endpoint nobody asked for: %+v", i, extra)
			}
		}
	}
	// The six providers the registry gained after this list was written, in the
	// registry's order (plan 434 put Qianfan and StepFun between Tencent and Ark).
	wantNew := []string{"meituan", "tencent", "qianfan", "stepfun", "volcengine", "byteplus"}
	generated := providerGroups[len(old):]
	if len(generated) != len(wantNew) {
		t.Fatalf("generated %d new groups %+v, want %v", len(generated), generated, wantNew)
	}
	for i, provider := range wantNew {
		group := generated[i]
		if len(group.Options) == 0 || group.Options[0].Provider != provider {
			t.Fatalf("new group %d = %+v, want provider %q", i, group, provider)
		}
		for _, option := range group.Options {
			if option.Provider != provider || option.DefaultBaseURL == "" || option.APIKeyLabel == "" {
				t.Fatalf("%s choice is incomplete: %+v", provider, option)
			}
			if option.Subscription != "" || option.Custom {
				t.Fatalf("%s is a key provider, not a sign-in: %+v", provider, option)
			}
		}
	}
	// Z.AI's Coding Plan endpoints are offered (owner 2026-11-07), with the
	// protocol each host speaks.
	var zhipuaiChoices []providerChoice
	for _, group := range providerGroups {
		for _, option := range group.Options {
			if option.Provider == "zhipuai" {
				zhipuaiChoices = append(zhipuaiChoices, option)
			}
		}
	}
	if len(zhipuaiChoices) != 6 {
		t.Fatalf("zhipuai choices = %d, want 6", len(zhipuaiChoices))
	}
	anthropicProtocol := 0
	for _, option := range zhipuaiChoices {
		if !option.SupportsAPIPath {
			anthropicProtocol++
		}
	}
	if anthropicProtocol != 2 {
		t.Fatalf("zhipuai Messages endpoints = %d, want 2", anthropicProtocol)
	}
}

// The endpoint row the person picks decides the protocol its row is saved with,
// not the provider's default one. MiniMax serves Chat Completions and Anthropic
// Messages on one host, so a row that took the provider's default path asked
// https://api.minimax.cn/v1/v1/messages — a 404 the vendor answers with
// "404 page not found" (owner 2026-12-04: configuring MiniMax this way and then
// talking to it failed with exactly that).
func TestProviderEndpointRowKeepsItsOwnProtocol(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider string
		label    string
		wantURL  string
	}{
		{
			name: "MiniMax CN Chat Completions", provider: "minimax",
			label:   "CN (OpenAI Chat Completions)",
			wantURL: "https://api.minimax.cn/v1/chat/completions",
		},
		{
			name: "MiniMax CN Messages", provider: "minimax",
			label:   "MiniMax API key (CN)",
			wantURL: "https://api.minimax.cn/anthropic/v1/messages",
		},
		{
			name: "BaiLian Anthropic", provider: "alibaba",
			label:   "Anthropic China",
			wantURL: "https://dashscope.aliyuncs.com/apps/anthropic/v1/messages",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
			defer setup.closeState()
			choice, ok := providerChoiceNamed(tc.provider, tc.label)
			if !ok {
				t.Fatalf("%s offers no %q endpoint", tc.provider, tc.label)
			}
			setup.setChoice(choice)
			setup.model = "endpoint-model"
			opts := setup.options()
			// The identity the save normalizes, composed into the URL the client
			// finally asks, is the one thing a person can check against the docs.
			_, _, baseURL, apiPath := appcfg.NormalizeLLMModelIdentity(
				opts.Provider, opts.Model, opts.BaseURL, opts.APIPath)
			if got := baseURL + apiPath; got != tc.wantURL {
				t.Fatalf("request URL = %q, want %q", got, tc.wantURL)
			}
		})
	}
}

// providerChoiceNamed finds the row the provider page renders for one endpoint.
func providerChoiceNamed(provider, label string) (providerChoice, bool) {
	for _, group := range providerGroups {
		for _, option := range group.Options {
			if option.Provider == provider && option.Label == label {
				return option, true
			}
		}
	}
	return providerChoice{}, false
}

// optionsRequestURL is the URL the row a flow would save is finally asked at:
// the identity the save normalizes, composed the way the client composes it.
func optionsRequestURL(opts process.Options) string {
	_, _, baseURL, apiPath := appcfg.NormalizeLLMModelIdentity(
		opts.Provider, opts.Model, opts.BaseURL, opts.APIPath)
	return baseURL + apiPath
}

// Reopening the flow on the row this defect wrote repairs it rather than
// repeating it: the stored path is the provider's default protocol, which says
// nothing about the endpoint — and it is the value the flow used to leave behind
// when it dropped the endpoint's own.
func TestReopeningTheFlowRepairsAStoredDefaultPath(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{})
	cfg.Defaults.Provider = "minimax"
	cfg.CurrentBaseURL = "https://api.minimax.cn/v1"
	cfg.CurrentAPIPath = appcfg.APIPathAnthropicMessages
	setup := newLLMSetup(cfg)
	defer setup.closeState()
	choice, ok := providerChoiceNamed("minimax", "CN (OpenAI Chat Completions)")
	if !ok {
		t.Fatal("MiniMax offers no Chat Completions endpoint")
	}
	setup.setChoice(choice)
	setup.model = "MiniMax-M4"
	if got, want := optionsRequestURL(setup.options()), "https://api.minimax.cn/v1/chat/completions"; got != want {
		t.Fatalf("request URL = %q, want %q", got, want)
	}
}

// A protocol the person chose for themselves is a fact about their row, not a
// default: reopening the flow on it keeps it.
func TestReopeningTheFlowKeepsAChosenProtocol(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{})
	cfg.Defaults.Provider = "openai"
	cfg.CurrentBaseURL = "https://api.openai.com/v1"
	cfg.CurrentAPIPath = appcfg.APIPathResponses
	setup := newLLMSetup(cfg)
	defer setup.closeState()
	choice, ok := providerChoiceNamed("openai", "OpenAI API key")
	if !ok {
		t.Fatal("OpenAI has no API-key row")
	}
	setup.setChoice(choice)
	setup.model = "gpt-5.5"
	if got, want := optionsRequestURL(setup.options()), "https://api.openai.com/v1/responses"; got != want {
		t.Fatalf("request URL = %q, want %q", got, want)
	}
}

// 「Change endpoint…」 takes the protocol of the address typed when that address
// is one of the provider's rows: an Anthropic row moved onto the /v1 host must
// not keep /v1/messages, which is the mistake this flow made on its own.
func TestChangeEndpointTakesTheTypedAddressesProtocol(t *testing.T) {
	setup := newLLMSetup(setupTestConfig(t, &fakeSelector{inputs: []string{"https://api.minimax.cn/v1"}}))
	defer setup.closeState()
	choice, ok := providerChoiceNamed("minimax", "MiniMax API key (CN)")
	if !ok {
		t.Fatal("MiniMax offers no CN Messages endpoint")
	}
	setup.setChoice(choice)
	if err := setup.editEndpoint(); err != nil {
		t.Fatalf("editEndpoint: %v", err)
	}
	if got, want := setup.baseURL+setup.apiPath, "https://api.minimax.cn/v1/chat/completions"; got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

// TestRegistryCarriesTheClientConstants pins the two endpoint values pkg/config
// had to copy (it may not import the provider packages): the sign-in endpoints
// must stay the ones the clients build against.
func TestRegistryCarriesTheClientConstants(t *testing.T) {
	chatgpt, ok := appcfg.BuiltinProviderByID("chatgpt")
	if !ok || chatgpt.Endpoints[0].BaseURL != openai.CodexBaseURL {
		t.Fatalf("chatgpt endpoint = %+v, want %q", chatgpt.Endpoints, openai.CodexBaseURL)
	}
	openCode, ok := appcfg.BuiltinProviderByID("opencode-go")
	if !ok || openCode.Endpoints[0].BaseURL != opencode.ProviderBaseURL("opencode-go") {
		t.Fatalf("opencode-go endpoint = %+v, want %q", openCode.Endpoints, opencode.ProviderBaseURL("opencode-go"))
	}
	// The first page's sign-in rows are generated from those same registry
	// endpoints.
	chatGPTRow := subscriptionChoice(chatGPTLike())
	if chatGPTRow.Provider != "chatgpt" {
		t.Fatalf("generated chatgpt row = %+v", chatGPTRow)
	}
	openCodeRow := subscriptionChoice(openCodeLike())
	if openCodeRow.Provider != "opencode-go" {
		t.Fatalf("generated opencode-go row = %+v", openCodeRow)
	}
	// A sign-in's endpoint comes from the login, never from the row, so the row
	// itself names no base url (the offers page shows the real one per model).
	if chatGPTRow.DefaultBaseURL != "" || openCodeRow.DefaultBaseURL != "" {
		t.Fatalf("sign-in rows carry %q/%q, want no base url of their own", chatGPTRow.DefaultBaseURL, openCodeRow.DefaultBaseURL)
	}
}

// The subscription flow asks twice: which models to add, and then which of them
// the agent may pick for subagents on its own (283, owner 2026-11-10). The
// second answer is written on the rows the sign-in just wrote, addressed by the
// ids Provision returned, in the order the offers were ticked.
func TestConfigureSubscriptionWritesTheSubagentSwitchByRowID(t *testing.T) {
	sub := chatGPTLike()
	browserMachine(t)
	cfg := setupTestConfig(t, &fakeSelector{
		confirms: []bool{true},
		selects:  []string{"gpt-second", subagentsYes},
	})
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if len(sub.provisioned) != 1 || len(sub.provisioned[0]) != 1 {
		t.Fatalf("provisioned = %#v, want one write of the one model chosen", sub.provisioned)
	}
	// The switch is one page of its own now, not a check list of models.
	selector := cfg.Selector.(*fakeSelector)
	if len(selector.multiLabels) != 0 {
		t.Fatalf("check lists = %#v, the model and the authorization are single choices", selector.multiLabels)
	}
	subagentPage := false
	for _, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Subagents\n") {
			subagentPage = true
		}
	}
	if !subagentPage {
		t.Fatalf("pages = %#v, want the subagent authorization page", selector.selectLabels)
	}
	// The rows the sign-in wrote are the model's; the switch, the default and
	// the session's model are the caller's own Execute (plan 311).
	if opts.Model != "gpt-second" || !opts.SubagentAllowed {
		t.Fatalf("options = %+v, want the chosen model with this flow's answer", opts)
	}
	rt := process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	rep, err := process.Execute(rt, opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	row := readRow(t, cfg, rep.ModelID)
	if !row.SubagentAllowed {
		t.Fatalf("row = %+v, want this flow's answer saved onto it", row)
	}
	if row.Source != sub.id {
		t.Fatalf("row source = %q, want the sign-in that wrote it", row.Source)
	}
}

// An installation that already holds the row opens the page on that row's
// switch, so stepping through a save keeps a user's earlier answer; a row that
// predates the switch opens closed.
func TestSubagentPageDefaultsToTheStoredSwitch(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{})
	db, err := process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	if _, err := (&state.LLMModelStore{DB: db}).Create(context.Background(), state.LLMModel{
		Provider: appcfg.CustomProvider, Model: "gpt-4o", BaseURL: "https://api.example.com/v1",
		APIPath: appcfg.APIPathChatCompletions, APIKey: "sk-old", SubagentAllowed: true,
	}); err != nil {
		t.Fatalf("seed the row: %v", err)
	}
	_ = db.Close()

	setup := newLLMSetup(cfg)
	// pickSubagents opens the setup's state handle; the full install closes it
	// on the way out, and a direct call must do the same before the temp home
	// is removed — Windows cannot delete a database a handle still holds.
	t.Cleanup(setup.closeState)
	setup.setChoice(customChoice())
	setup.model = "gpt-4o"
	setup.baseURL = "https://api.example.com/v1"
	setup.apiPath = appcfg.APIPathChatCompletions
	allowed, err := setup.pickSubagents()
	if err != nil {
		t.Fatalf("pickSubagents: %v", err)
	}
	if !allowed || !setup.subagentAllowed {
		t.Fatalf("answer = %t/%t, want the stored yes", allowed, setup.subagentAllowed)
	}
	selector := cfg.Selector.(*fakeSelector)
	if got := selector.selectDefaults[len(selector.selectDefaults)-1]; got != subagentsYes {
		t.Fatalf("page default = %q, want the stored yes", got)
	}
	if got := setup.reviewFacts(); !containsFact(got, "Subagents", subagentsYes) {
		t.Fatalf("review facts = %#v, want the Subagents line", got)
	}

	// A row the install never authorized opens on No, and so does a row that
	// does not exist yet.
	other := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	t.Cleanup(other.closeState)
	other.setChoice(customChoice())
	other.model = "gpt-4o-mini"
	other.baseURL = "https://api.example.com/v1"
	other.apiPath = appcfg.APIPathChatCompletions
	if _, err := other.pickSubagents(); err != nil {
		t.Fatalf("pickSubagents: %v", err)
	}
	if other.subagentAllowed {
		t.Fatalf("subagentAllowed = true, want the closed default")
	}
}

// containsFact reports whether the review lists the given label with the value.
func containsFact(facts []turn.StatusFact, label, value string) bool {
	for _, fact := range facts {
		if fact.Label == label {
			return fact.Value == value
		}
	}
	return false
}

// A device flow whose login carries no short code (a PKCE browser-confirm
// flow, like a subscription plugin's) shows the address as the whole
// instruction: an empty code box, or "enter this code" wording, would send the
// user hunting for a code that does not exist.
func TestConfigureSubscriptionDeviceFlowWithoutAUserCode(t *testing.T) {
	sub := openCodeLike()
	sub.login = newFakeLogin("https://opencode.ai/auth", "")
	opened := browserMachine(t)
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &fakeSelector{confirms: []bool{true}, selects: []string{"glm-5.3", "high", subagentsNo}})
	cfg.Output = out
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if sub.startedFlow != subscription.FlowDeviceCode {
		t.Fatalf("flow = %q", sub.startedFlow)
	}
	if len(*opened) != 1 || (*opened)[0] != "https://opencode.ai/auth" {
		t.Fatalf("opened %v, want the address the page shows", *opened)
	}
	page := out.String()
	if !strings.Contains(page, "Open https://opencode.ai/auth to sign in.") {
		t.Fatalf("sign-in page = %q, want it to name the address as the instruction", page)
	}
	if strings.Contains(page, "enter this code") {
		t.Fatalf("sign-in page = %q, must not mention a code", page)
	}
	if opts.Provider != "opencode-go" || opts.APIKey != "" {
		t.Fatalf("options = %+v", opts)
	}
}

// offerRowSeed writes the row an earlier /connect run would have left for one of
// the subscription's offers.
func offerRowSeed(t *testing.T, cfg PromptConfig, sub *fakeSubscription, offer subscription.Offer, key string) string {
	t.Helper()
	db, err := process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("state db: %v", err)
	}
	defer db.Close()
	id, err := process.UpsertLLMModel(context.Background(), db, process.LLMModelInput{
		Provider: offer.Provider, Model: offer.Model, BaseURL: offer.BaseURL, APIPath: offer.APIPath,
		APIKey: &key, Source: sub.id, SourcePlan: offer.Plan,
	})
	if err != nil {
		t.Fatalf("seed row: %v", err)
	}
	return id
}

// The models page opens on what /model already runs: the rows a previous sign-in
// wrote are ticked, across both of Ark's plans. (The fake plan still refuses its
// first write and takes the pasted key, so the flow completes; whether a held row
// asks for a key at all is the subscription's own answer, pinned in
// pkg/subscription's tests.)
func TestOffersPageOpensOnTheModelsAlreadyAdded(t *testing.T) {
	sub := volcengineLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.offers = append(sub.offers, subscription.Offer{
		Subscription: "volcengine", Provider: "volcengine", Model: "glm-5.3",
		BaseURL: "https://ark.cn-beijing.volces.com/api/plan", APIPath: "/v1/messages",
		Plan: "agent-plan", PlanLabel: "Agent Plan",
	})
	selector := &fakeSelector{inputs: []string{"placeholder-key"}, selects: []string{"glm-5.3", "low", subagentsNo}}
	cfg := setupTestConfig(t, selector)
	offerRowSeed(t, cfg, sub, sub.offers[1], "placeholder-plan-key")

	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "glm-5.3" {
		t.Fatalf("options = %+v, want the model that was already added", opts)
	}
	if got := selector.selectDefaults[0]; got != "glm-5.3" {
		t.Fatalf("the page opened on %q, want the already added row", got)
	}
}

// A login-backed row carries the endpoint its model speaks when a legacy
// configuration wrote it, and none when /connect writes it: the login decides
// the endpoint either way, so both are the same model in /model and both are
// ticked. The offer below is the production shape — a login listing names no
// API path (`opencode.go` goes through `offersFromRecords`) — while the row a
// pre-table configuration left behind carries the path it displays.
func TestOffersPageOpensOnALoginRowWhateverPathItShows(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	// openCodeLike's offers carry a path for the rows they write; a real login
	// listing carries none.
	sub.offers[1].APIPath = ""
	selector := &fakeSelector{selects: []string{"kimi-k3", "max", subagentsNo}}
	cfg := setupTestConfig(t, selector)
	legacy := sub.offers[1]
	legacy.APIPath = "/chat/completions"
	offerRowSeed(t, cfg, sub, legacy, "")

	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "kimi-k3" {
		t.Fatalf("options = %+v, want the model that was already added", opts)
	}
	if got := selector.selectDefaults[0]; got != "kimi-k3" {
		t.Fatalf("the page opened on %q, want the row a legacy path wrote", got)
	}
}

// setupWaitSelector is a selector that can own the terminal during a sign-in
// wait: it records that the setup asked, and answers either the flow's outcome
// or the abandonment a person pressing Esc gives. Embedded in *fakeSelector so
// every other page answers as before.
type setupWaitSelector struct {
	*fakeSelector
	// awaitErr is what the wait answers instead of the flow's outcome:
	// ErrCancelled for an abandoned sign-in, nil to deliver the outcome.
	awaitErr error
	// release, when set, ends the held login before the outcome is consumed, so
	// a case that delivers the flow's outcome has one to deliver.
	release func()

	calls    int
	doneLive bool
}

func (s *setupWaitSelector) AwaitSignIn(done <-chan error) error {
	s.calls++
	s.doneLive = done != nil
	if s.release != nil {
		s.release()
	}
	if s.awaitErr != nil {
		return s.awaitErr
	}
	return <-done
}

// Esc on the wait page abandons the sign-in: the page stays in the transcript,
// the flow is cancelled, nothing is written, and the wizard steps back to the
// provider list instead of carrying on to the offers page.
func TestConfigureSubscriptionWaitOwnsTheInputAndStepsBackOnEscape(t *testing.T) {
	sub := openCodeLike()
	headlessMachine(t)
	out := &bytes.Buffer{}
	selector := &setupWaitSelector{fakeSelector: &fakeSelector{confirms: []bool{true}}, awaitErr: ErrCancelled}
	cfg := setupTestConfig(t, selector)
	cfg.Output = out
	// The flow is still waiting for the person in the browser: the wait must
	// resolve it, not find it already finished.
	sub.login.waitRelease = make(chan error, 1)

	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil {
		t.Fatalf("configure err=%v", err)
	}
	if ok {
		t.Fatal("the setup saved after the sign-in was abandoned")
	}
	if selector.calls != 1 || !selector.doneLive {
		t.Fatalf("wait calls = %d done live = %t, want one wait on a live channel", selector.calls, selector.doneLive)
	}
	for _, want := range []string{
		"Open https://opencode.ai/auth and enter this code.",
		"QK7M-2PLX",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("sign-in page = %q, want it to carry %q", out.String(), want)
		}
	}
	if !sub.login.canceled {
		t.Fatal("the abandoned sign-in was left running")
	}
	if sub.offerCalls != 0 || len(sub.provisioned) != 0 {
		t.Fatalf("offers = %d provisioned = %d, want the wizard to step back", sub.offerCalls, len(sub.provisioned))
	}
	if opts.Provider != "" || opts.Model != "" {
		t.Fatalf("options = %+v, want none", opts)
	}
}

// A sign-in that finishes in the browser while the wait owns the input carries
// on to the offers page exactly as Login.Wait did.
func TestConfigureSubscriptionWaitDeliversTheOutcome(t *testing.T) {
	sub := openCodeLike()
	headlessMachine(t)
	selector := &setupWaitSelector{fakeSelector: &fakeSelector{confirms: []bool{true}, selects: []string{"glm-5.3", "high", subagentsNo}}}
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if selector.calls != 1 || !selector.doneLive {
		t.Fatalf("wait calls = %d done live = %t, want one wait on a live channel", selector.calls, selector.doneLive)
	}
	if opts.Provider != "opencode-go" || opts.Model != "glm-5.3" {
		t.Fatalf("options = %+v, want the plan's default offer", opts)
	}
}

// A flow that failed on its own terms reaches the caller as that error: only the
// person abandoning the sign-in is a step back.
func TestConfigureSubscriptionWaitPropagatesTheFlowError(t *testing.T) {
	sub := openCodeLike()
	headlessMachine(t)
	expired := errors.New("code expired")
	sub.login.waitErr = expired
	selector := &setupWaitSelector{fakeSelector: &fakeSelector{confirms: []bool{true}, selects: []string{"glm-5.3", "high", subagentsNo}}}
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if !errors.Is(err, expired) {
		t.Fatalf("configure err=%v, want the flow's error", err)
	}
	if ok {
		t.Fatal("the setup saved after the sign-in failed")
	}
}

// A selector that cannot own the terminal (a line selector, a non-TTY run) waits
// for the flow's outcome instead, exactly as before.
func TestConfigureSubscriptionPlainSelectorStillWaits(t *testing.T) {
	sub := openCodeLike()
	headlessMachine(t)
	opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, &fakeSelector{
		confirms: []bool{true},
		selects:  []string{"glm-5.3", "high", subagentsNo},
	}), sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Provider != "opencode-go" || opts.Model != "glm-5.3" {
		t.Fatalf("options = %+v, want the plan's default offer", opts)
	}
}

// --- /connect panels: the surface a real terminal drives (plan 312) ---

// connectPanel is /connect as a real terminal has it: the raw selector's own
// pages, reading the keys a test types into its pipe, over a viewport renderer
// the test reads the screen from. A sign-in's own address, code, callback field
// and fetch state belong on that screen, never in the transcript.
type connectPanel struct {
	*rawSelector
	keys   *os.File
	render *Renderer
}

func newConnectPanel(t *testing.T, width, height int) *connectPanel {
	t.Helper()
	// The panel owns the terminal while it runs, and a platform whose reads
	// cannot be gated has no way to take it from the reader: there the setup
	// shows its page as text instead. These cases drive the panel itself, so
	// they skip rather than wait for a page that never comes.
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	render := newComposerRenderer(t, width, height)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		pr.Close()
		pw.Close()
	})
	return &connectPanel{rawSelector: newRawSelector(pr, render), keys: pw, render: render}
}

// typeKeys types what a person presses into the terminal the selector holds.
func (p *connectPanel) typeKeys(t *testing.T, keys string) {
	t.Helper()
	if _, err := p.keys.WriteString(keys); err != nil {
		t.Fatalf("type %q: %v", keys, err)
	}
}

// setupAnswer is what one setup run returned.
type setupAnswer struct {
	opts process.Options
	ok   bool
	err  error
}

// start runs the setup on this subscription from the page its saved state
// starts on.
func startConnectSetup(t *testing.T, cfg PromptConfig, sub *fakeSubscription) <-chan setupAnswer {
	t.Helper()
	withSubscriptions(t, sub)
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.page = subscriptionStartPage(sub)
	answer := make(chan setupAnswer, 1)
	go func() {
		opts, ok, err := setup.run()
		answer <- setupAnswer{opts: opts, ok: ok, err: err}
	}()
	return answer
}

// finish ends a run: Esc is the person leaving the page they are on, and closing
// the pipe is the terminal going away, which ends whatever page the setup steps
// back to.
func (p *connectPanel) finish(t *testing.T, answer <-chan setupAnswer) setupAnswer {
	t.Helper()
	p.typeKeys(t, "\x1b")
	p.keys.Close()
	select {
	case got := <-answer:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("the setup did not return after the sign-in page was closed")
		return setupAnswer{}
	}
}

// transcriptText is everything the retained transcript holds: the container a
// sign-in's own pages must stay out of.
func transcriptText(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, block := range r.vm.blocks {
		b.WriteString(stripAnsi(block.frame.Content))
		b.WriteByte('\n')
	}
	return b.String()
}

// paintedPanelText is the panel the overlay area is showing, empty when none is.
func paintedPanelText(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.overlayPanel == nil {
		return ""
	}
	var b strings.Builder
	for _, line := range r.vpLastComposer.lines {
		b.WriteString(stripAnsi(line))
		b.WriteByte('\n')
	}
	return b.String()
}

// waitForPanelText waits until the painted panel carries needle and answers the
// panel's text either way, so the caller decides what a miss means.
func waitForPanelText(r *Renderer, needle string) string {
	return waitForPanelTextFor(r, needle, 5*time.Second)
}

// waitForPanelTextFor is waitForPanelText with its own patience. Every page a
// real terminal opens costs the input pause's retry window (about two seconds
// with no background reader to acknowledge it), so a run that opens several
// pages in a row needs more than the default to watch one of them.
func waitForPanelTextFor(r *Renderer, needle string, within time.Duration) string {
	deadline := time.Now().Add(within)
	for {
		text := paintedPanelText(r)
		if strings.Contains(text, needle) || time.Now().After(deadline) {
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// confirmPageHints are the key hints the confirmation a sign-in asks before it
// starts draws, one per answer it opens on. Its text also names the provider
// ("Sign in with <label>"), so a test that waits for a needle the confirmation
// page happens to carry gets that page back instead of the sign-in page — and
// then asserts on the wrong one. It is a race, so it only shows up sometimes.
var confirmPageHints = []string{
	"y to confirm n or enter to decline",
	"y or enter to confirm n to decline",
}

// waitForSignInPage is waitForPanelText for a page that comes after that
// confirmation: it refuses to hand the confirmation back, so a needle that is not
// unique to the sign-in page fails loudly with the reason instead of being
// asserted on.
func waitForSignInPage(t *testing.T, r *Renderer, needle string) string {
	t.Helper()
	text := waitForPanelText(r, needle)
	for _, hint := range confirmPageHints {
		if strings.Contains(text, hint) {
			t.Fatalf("the panel is still the confirmation page; pass a needle only the sign-in page carries (waiting for %q):\n%s", needle, text)
		}
	}
	return text
}

// waitUntil waits until cond holds, and reports whether it did.
func waitUntil(cond func() bool) bool {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// panelLogin is a sign-in the setup reads while a test drives it: the flow runs
// in the setup's goroutine and the test publishes what it learns, so every field
// is behind the lock.
type panelLogin struct {
	mu        sync.Mutex
	url       string
	code      string
	expires   time.Time
	submitted []string
	canceled  bool
	release   chan error
}

func newPanelLogin(url, code string) *panelLogin {
	return &panelLogin{url: url, code: code, release: make(chan error, 1)}
}

// publish is the flow learning what its provider answered, later than it
// started.
func (l *panelLogin) publish(url, code string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.url, l.code = url, code
}

func (l *panelLogin) AuthorizeURL() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.url
}

func (l *panelLogin) UserCode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.code
}

// DeviceCodeInfo is the whole snapshot a page reads to show an expiry, read under
// one lock so a late address and its deadline cannot be paired with each other's
// stale half.
func (l *panelLogin) DeviceCodeInfo() subscription.DeviceCodeInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return subscription.DeviceCodeInfo{AuthorizeURL: l.url, UserCode: l.code, ExpiresAt: l.expires}
}

func (l *panelLogin) Submit(_ context.Context, pasted string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.submitted = append(l.submitted, pasted)
	return nil
}

func (l *panelLogin) Wait(ctx context.Context) error {
	select {
	case err := <-l.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *panelLogin) Cancel() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.canceled = true
}

func (l *panelLogin) sent() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.submitted...)
}

// A device-code sign-in's address and code are the panel's: printed into the
// transcript they scroll away from the wait that needs them, which is the
// reported bug — and it is the same for every subscription, not just Ark's.
func TestConnectSetupPanelDeviceSignInStaysInThePanel(t *testing.T) {
	sub := openCodeLike()
	opened := browserMachine(t)
	sub.panelLogin = newPanelLogin("https://opencode.ai/auth", "QK7M-2PLX")
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg.Context = ctx
	answer := startConnectSetup(t, cfg, sub)

	panel.typeKeys(t, "y\r") // the confirmation page opens the sign-in
	shown := waitForSignInPage(t, panel.render, "QK7M-2PLX")
	failure := ""
	if !strings.Contains(shown, "QK7M-2PLX") {
		failure = fmt.Sprintf("the sign-in panel never showed the device code; the page went to the transcript instead:\n%s", transcriptText(panel.render))
	} else if text := transcriptText(panel.render); strings.Contains(text, "QK7M-2PLX") || strings.Contains(text, "https://opencode.ai/auth") {
		failure = fmt.Sprintf("the sign-in page was also written into the transcript:\n%s", text)
	}
	got := panel.finish(t, answer)
	if failure != "" {
		t.Fatal(failure)
	}
	if len(*opened) != 1 || (*opened)[0] != "https://opencode.ai/auth" {
		t.Fatalf("opened %v, want the sign-in page opened once", *opened)
	}
	if sub.offerCalls != 0 || len(sub.provisioned) != 0 || got.ok {
		t.Fatalf("offers = %d provisioned = %d ok = %t, want the abandoned sign-in to write nothing", sub.offerCalls, len(sub.provisioned), got.ok)
	}
}

// The paste flow keeps the address, the instruction and the field in one panel:
// the address in the transcript is what the person has to copy back by hand, so
// splitting them is the same bug in another flow.
func TestConnectSetupPanelPasteSignInStaysInThePanel(t *testing.T) {
	sub := chatGPTLike()
	opened := headlessMachine(t)
	sub.panelLogin = newPanelLogin("https://auth.openai.com/authorize?state=abc", "")
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg.Context = ctx
	answer := startConnectSetup(t, cfg, sub)

	panel.typeKeys(t, "y\r")
	shown := waitForSignInPage(t, panel.render, "auth.openai.com")
	failure := ""
	if !strings.Contains(shown, "auth.openai.com") {
		failure = fmt.Sprintf("the paste panel never showed the address to open:\n%s", transcriptText(panel.render))
	} else if text := transcriptText(panel.render); strings.Contains(text, "auth.openai.com") {
		failure = fmt.Sprintf("the address went to the transcript as well:\n%s", text)
	}
	if failure == "" {
		const callback = "http://127.0.0.1:9/auth/callback?code=synthetic"
		panel.typeKeys(t, callback+"\r")
		if !waitUntil(func() bool { return len(sub.panelLogin.sent()) == 1 }) {
			failure = fmt.Sprintf("the panel never handed the pasted address to the flow; it shows:\n%s", paintedPanelText(panel.render))
		} else if sent := sub.panelLogin.sent(); sent[0] != callback {
			failure = fmt.Sprintf("submitted %q, want the pasted address", sent)
		} else if text := paintedPanelText(panel.render); text == "" {
			failure = "the panel closed on submit; the sign-in is still waiting for its turnaround"
		}
	}
	got := panel.finish(t, answer)
	if failure != "" {
		t.Fatal(failure)
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v, want no browser on a machine that pastes the callback", *opened)
	}
	if sub.offerCalls != 0 || len(sub.provisioned) != 0 || got.ok {
		t.Fatalf("offers = %d provisioned = %d ok = %t, want no model picked before the flow finishes", sub.offerCalls, len(sub.provisioned), got.ok)
	}
}

// Fetching a saved account's models is a /connect step with a command panel's
// status, and Esc cancels the request without signing in again.
func TestConnectSetupPanelFetchStaysInThePanel(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	browserMachine(t)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg.Context = ctx
	release := make(chan struct{})
	var releaseOnce sync.Once
	// attempts counts the requests this test let the flow make. It is a channel
	// because the request runs beside the setup's goroutine, which a cancelled
	// fetch never joins: only an edge like this can observe it without a race.
	attempts := make(chan struct{}, 4)
	sub.offersFn = func(int) ([]subscription.Offer, error) {
		attempts <- struct{}{}
		<-release
		return nil, errors.New("the listing was refused")
	}
	answer := startConnectSetup(t, cfg, sub)

	shown := waitForPanelText(panel.render, "Fetching this account's available models")
	failure := ""
	if !strings.Contains(shown, "Fetching this account's available models") {
		failure = fmt.Sprintf("the fetch never reached a panel; it was written to the transcript:\n%s", transcriptText(panel.render))
	} else if text := transcriptText(panel.render); strings.Contains(text, "Fetching this account's") {
		failure = fmt.Sprintf("the fetch state was written into the transcript as well:\n%s", text)
	}
	panel.typeKeys(t, "\x1b")
	// Esc cancels this request and steps back to the list of sign-ins — not into a
	// retry (which would fetch again) and not towards a page that would sign in
	// again. The provider page's title is pickProvider's, for the onboarding this
	// config is not (setupTestConfig leaves PromptConfig.Onboarding false).
	if back := waitForPanelText(panel.render, "Connect a model"); !strings.Contains(back, "Connect a model") {
		failure = fmt.Sprintf("Esc during the fetch did not return to the sign-in list; the panel shows:\n%s", back)
	}
	releaseOnce.Do(func() { close(release) })
	panel.keys.Close()
	var got setupAnswer
	select {
	case got = <-answer:
	case <-time.After(10 * time.Second):
		t.Fatal("the setup did not return after the model request was cancelled")
	}
	if failure != "" {
		t.Fatal(failure)
	}
	// Nothing was fetched again, nothing signed in again and nothing was written:
	// a cancelled request is not a failure to retry and not a success to act on.
	if got := len(attempts); got != 1 {
		t.Fatalf("listing calls = %d, want the cancelled request alone", got)
	}
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d, want none for a login this machine holds", sub.startCalls)
	}
	if got.ok || got.opts.Provider != "" {
		t.Fatalf("configure ok=%t options=%+v, want the cancelled flow to write nothing", got.ok, got.opts)
	}
	if len(sub.provisioned) != 0 {
		t.Fatalf("provisioned %+v, want nothing written", sub.provisioned)
	}
}

// startCustomConnectionSetup runs the wizard from the custom form's connection
// page with the form already answered — the page a person reaches after the
// model, its levels and its default.
func startCustomConnectionSetup(t *testing.T, cfg PromptConfig, in process.LLMModelInput) <-chan setupAnswer {
	t.Helper()
	setup := newLLMSetup(cfg)
	setup.setChoice(customChoice())
	setup.baseURL, setup.apiPath, setup.urlVerbatim = in.BaseURL, in.APIPath, in.URLVerbatim
	setup.apiKey, setup.model = *in.APIKey, in.Model
	setup.page = setupPageConnection
	answer := make(chan setupAnswer, 1)
	go func() {
		opts, ok, err := setup.run()
		answer <- setupAnswer{opts: opts, ok: ok, err: err}
	}()
	return answer
}

// customConnectionInput is the step-5 row the connect panel was reported on: a
// custom model speaking Chat Completions to one exact URL.
func customConnectionInput() process.LLMModelInput {
	return process.LLMModelInput{
		Provider: appcfg.CustomProvider, Model: "step-5",
		BaseURL: "https://api.example.com/v1/chat/completions",
		APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-live"), URLVerbatim: true,
	}
}

// The connection test is a /connect stage, like a sign-in's model fetch: once
// the question is answered the panel says what it is waiting for and takes Esc.
// The wait used to drop back to the main screen with its composer locked for up
// to the probe's whole deadline, with nothing to say why.
func TestConnectSetupPanelTestConnectionStaysInThePanel(t *testing.T) {
	useSetupTestCatalog(t)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cfg.Context = ctx
	requestCtx := make(chan context.Context, 1)
	previous := probeLLMModel
	probeLLMModel = func(ctx context.Context, _ process.LLMModelInput) error {
		requestCtx <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(func() { probeLLMModel = previous })
	answer := startCustomConnectionSetup(t, cfg, customConnectionInput())

	panel.typeKeys(t, "y\r")
	var probeCtx context.Context
	select {
	case probeCtx = <-requestCtx:
	case <-time.After(20 * time.Second):
		t.Fatal("the connection test never started")
	}
	const waiting = "Sending one short request to https://api.example.com/v1/chat/completions"
	shown := waitForPanelTextFor(panel.render, waiting, 20*time.Second)
	failure := ""
	// The hint row is drawn in the key hints' own lower case ("esc to go back").
	if !strings.Contains(shown, waiting) || !strings.Contains(strings.ToLower(shown), "esc to cancel") {
		failure = fmt.Sprintf("the wait never became a panel that says what it waits for:\n%s", shown)
	} else if text := transcriptText(panel.render); strings.Contains(text, "Sending one short request") {
		failure = fmt.Sprintf("the wait was written into the transcript as well:\n%s", text)
	}
	// Esc on the page cancels the request beside it and goes back to the page
	// before the question; the context the request runs on is the stage's own.
	panel.typeKeys(t, "\x1b")
	if !waitUntil(func() bool { return probeCtx.Err() != nil }) {
		failure += "\nEsc did not cancel the request"
	}
	// Esc steps back one page, to the supported-inputs page before the
	// question.
	if back := waitForPanelTextFor(panel.render, "Supported inputs", 20*time.Second); !strings.Contains(back, "Supported inputs") {
		failure += fmt.Sprintf("\nEsc during the test did not return to the page before it; the panel shows:\n%s", back)
	}
	got := panel.finish(t, answer)
	if failure != "" {
		t.Fatal(failure)
	}
	if got.ok || got.opts.Model != "" {
		t.Fatalf("answer = %+v, want the wizard to step back with nothing saved", got)
	}
}

// A request that answers reports on the panel the question's page always gave —
// the failure and "Nothing was saved." — and then goes back a page, as before.
func TestConnectSetupPanelTestConnectionReportsItsAnswer(t *testing.T) {
	useSetupTestCatalog(t)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cfg.Context = ctx
	release := make(chan struct{})
	previous := probeLLMModel
	probeLLMModel = func(context.Context, process.LLMModelInput) error {
		<-release
		return errors.New("the API key was refused")
	}
	t.Cleanup(func() { probeLLMModel = previous })
	answer := startCustomConnectionSetup(t, cfg, customConnectionInput())

	panel.typeKeys(t, "y\r")
	if shown := waitForPanelTextFor(panel.render, "Sending one short request to", 20*time.Second); !strings.Contains(shown, "Sending one short request to") {
		t.Fatalf("the wait never became a panel:\n%s", shown)
	}
	close(release)
	shown := waitForPanelTextFor(panel.render, "Connection failed", 20*time.Second)
	failure := ""
	if !strings.Contains(shown, "Connection failed") || !strings.Contains(shown, "the API key was refused") || !strings.Contains(shown, "Nothing was saved.") {
		failure = fmt.Sprintf("the request's answer never reached the panel:\n%s", shown)
	}
	panel.typeKeys(t, "\x1b")
	if back := waitForPanelTextFor(panel.render, "Supported inputs", 20*time.Second); !strings.Contains(back, "Supported inputs") {
		failure += fmt.Sprintf("\na failed test did not go back a page; the panel shows:\n%s", back)
	}
	panel.keys.Close()
	var got setupAnswer
	select {
	case got = <-answer:
	case <-time.After(20 * time.Second):
		t.Fatal("the setup did not return after the report was closed")
	}
	if failure != "" {
		t.Fatal(failure)
	}
	if got.ok || got.opts.Model != "" {
		t.Fatalf("answer = %+v, want a failed test to save nothing", got)
	}
}

// A selector with no panel cannot pretend the callback arrived: Esc on its paste
// page is the person stepping back, not a sign-in that then waits out the setup
// window.
func TestConnectSetupPanelPlainPasteEscapeCancels(t *testing.T) {
	sub := chatGPTLike()
	headlessMachine(t)
	sub.panelLogin = newPanelLogin("https://auth.openai.com/authorize?state=abc", "")
	selector := &cancellingPasteSelector{fakeSelector: &fakeSelector{confirms: []bool{true}}}
	cfg := setupTestConfig(t, selector)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cfg.Context = ctx
	_, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || ok {
		t.Fatalf("configure err=%v ok=%t, want the abandoned paste page to step back", err, ok)
	}
	if sent := sub.panelLogin.sent(); len(sent) != 0 {
		t.Fatalf("submitted %v, want nothing handed to the flow", sent)
	}
	if sub.offerCalls != 0 || len(sub.provisioned) != 0 {
		t.Fatalf("offers = %d provisioned = %d, want nothing fetched or written", sub.offerCalls, len(sub.provisioned))
	}
}

// cancellingPasteSelector is a selector whose paste page the person leaves with
// Esc: the plain contract's ok=false, and no error.
type cancellingPasteSelector struct {
	*fakeSelector
}

func (s *cancellingPasteSelector) Input(label string, defaultValue string) (string, bool, error) {
	s.inputLabels = append(s.inputLabels, label)
	return "", false, nil
}

// brokenPasteSelector is a selector whose paste page failed to read: the
// terminal is gone and the setup has to report that, not call a progress stop it
// never installed.
type brokenPasteSelector struct {
	*fakeSelector
	err error
}

func (s *brokenPasteSelector) Input(string, string) (string, bool, error) {
	return "", false, s.err
}

func TestConnectSetupPanelPlainPasteReadErrorIsReported(t *testing.T) {
	sub := chatGPTLike()
	headlessMachine(t)
	sub.panelLogin = newPanelLogin("https://auth.openai.com/authorize?state=abc", "")
	broken := errors.New("the terminal went away")
	selector := &brokenPasteSelector{fakeSelector: &fakeSelector{confirms: []bool{true}}, err: broken}
	_, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
	if !errors.Is(err, broken) || ok {
		t.Fatalf("configure err=%v ok=%t, want the read failure reported", err, ok)
	}
}

// failingOverlaySelector is a selector that has an overlay and cannot paint it:
// a report it cannot show is the caller's error, never a second copy written into
// the transcript.
type failingOverlaySelector struct {
	*fakeSelector
	err error
}

func (s *failingOverlaySelector) ShowInfo(string, string) error { return s.err }

func (s *failingOverlaySelector) ConfirmInfo(string, string, string) (bool, error) {
	return false, s.err
}

// A connection test whose report cannot be painted reports that failure instead
// of downgrading the same words into the transcript.
func TestConnectSetupPanelConnectionNoteErrorIsReported(t *testing.T) {
	stubLLMProbe(t, errors.New("the API key was refused"))
	paintErr := errors.New("the report could not be painted")
	out := &bytes.Buffer{}
	answers := &fakeSelector{multiSelects: [][]int{{}}}
	cfg := withCustomAnswers(setupTestConfig(t, answers), customAnswers{
		baseURL:  "https://api.example.com/v1",
		protocol: "OpenAI Chat Completions",
		key:      "sk-wrong",
		model:    "gpt-4o",
	})
	cfg.Selector = &failingOverlaySelector{fakeSelector: answers, err: paintErr}
	cfg.Output = out
	_, _, err := PromptMainLLMSetup(cfg)
	if !errors.Is(err, paintErr) {
		t.Fatalf("configure err=%v, want the overlay's own failure", err)
	}
	// The report's own words never reach the transcript. The wait's sentence
	// does — a selector with no stage panel says what it waits for as text,
	// like a sign-in's model fetch — and is not the report.
	for _, want := range []string{"Connection failed", "Nothing was saved."} {
		if strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want the report not downgraded into it", out.String())
		}
	}
	if !strings.Contains(out.String(), "Sending one short request to ") {
		t.Fatalf("output = %q, want the wait's sentence before the report", out.String())
	}
}

// The models page's own reports propagate the same way: a failed write is
// reported, not retried in a loop while its explanation goes to the transcript.
func TestConnectSetupPanelProvisionNoteErrorIsReported(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	browserMachine(t)
	sub.provisionFn = func(call int) error {
		if call == 1 {
			return errors.New("the console refused the write")
		}
		return nil
	}
	paintErr := errors.New("the report could not be painted")
	out := &bytes.Buffer{}
	cfg := setupTestConfig(t, &failingOverlaySelector{
		fakeSelector: &fakeSelector{selects: []string{"glm-5.3", "high", subagentsNo}},
		err:          paintErr,
	})
	cfg.Output = out
	_, _, err := runSubscriptionSetup(t, cfg, sub)
	if !errors.Is(err, paintErr) {
		t.Fatalf("configure err=%v, want the overlay's own failure", err)
	}
	// The fetch line is that surface's plain text and belongs there; the report
	// the overlay could not paint is what must not be downgraded into it.
	if text := out.String(); strings.Contains(text, "Adding the models failed") || strings.Contains(text, "console refused") {
		t.Fatalf("output = %q, want the unpaintable report kept out of it", text)
	}
}

// A device-code page's countdown is the code's own life, to the second and never
// negative: repainting it cannot extend it and an expired code does not become a
// negative time.
func TestConnectSetupPanelCountdownIsItsOwnDeadline(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		left time.Duration
		want string
	}{
		{10 * time.Minute, "10:00"},
		{9*time.Minute + 59*time.Second, "9:59"},
		{time.Minute, "1:00"},
		{59 * time.Second, "0:59"},
		{time.Second, "0:01"},
		{time.Millisecond, "0:01"},
		{0, "0:00"},
		{-time.Minute, "0:00"},
	}
	for _, tc := range cases {
		if got := signInCountdown(now.Add(tc.left), now); got != tc.want {
			t.Fatalf("countdown at %v = %q, want %q", tc.left, got, tc.want)
		}
	}
}

// A sign-in that issues no code is never described as one that asks for a code:
// the same device flow is a plain browser confirmation for the plugins that use
// it that way, and the page cannot know which it is before it has learned a code.
func TestConnectSetupPanelNoCodePluginWordsNameNoCode(t *testing.T) {
	prompt := signInPrompt("Qoder CN", subscription.FlowDeviceCode)
	if strings.Contains(strings.ToLower(prompt), "code") {
		t.Fatalf("sign-in prompt = %q, want no code it cannot know about", prompt)
	}
	if !strings.Contains(prompt, "opens the sign-in page for you to confirm") {
		t.Fatalf("sign-in prompt = %q, want the code-neutral confirmation", prompt)
	}
	if got := signInWaitingText("Qoder CN", subscription.FlowDeviceCode, false); strings.Contains(got, "code") {
		t.Fatalf("waiting text = %q, want no code it never showed", got)
	}
	if got := signInWaitingText("OpenCode", subscription.FlowDeviceCode, true); !strings.Contains(got, "confirm the code") {
		t.Fatalf("waiting text = %q, want the code the flow issued", got)
	}
}

// A login that publishes no snapshot still has the two getters every login has,
// and a page built from them shows what they answer.
func TestConnectSetupPanelReadsALoginWithoutASnapshot(t *testing.T) {
	login := newFakeLogin("https://signin.example.test/authorize", "ABCD-1234")
	if got := signInSnapshot(login); got.AuthorizeURL != "https://signin.example.test/authorize" || got.UserCode != "ABCD-1234" {
		t.Fatalf("snapshot = %+v, want the getters' answers", got)
	}
	page := &signInPanel{label: "Example", flow: subscription.FlowDeviceCode, login: login, browser: &connectBrowser{}}
	body := page.page().Body
	for _, want := range []string{"https://signin.example.test/authorize", "Code: ABCD-1234"} {
		if !strings.Contains(body, want) {
			t.Fatalf("panel body = %q, want it to carry %q", body, want)
		}
	}
	if strings.Contains(body, "expires in") {
		t.Fatalf("panel body = %q, want no countdown for a flow that published no expiry", body)
	}
}

// noCodeDeviceLike is a plugin-shaped device sign-in: the address to open, no
// code at all, so nothing on the page may ask for one.
func noCodeDeviceLike() *fakeSubscription {
	sub := &fakeSubscription{
		id: "plugin-device", label: "WorkBuddy",
		flows: []string{subscription.FlowDeviceCode},
		check: turn.SignInCheck{State: turn.SignInMissing},
		offers: []subscription.Offer{
			{Subscription: "plugin-device", Provider: "plugin-device", Model: "wb-model", BaseURL: "https://plugin.example.test", APIPath: "/v1/chat/completions", Default: true},
		},
	}
	sub.panelLogin = newPanelLogin("https://plugin.example.test/authorize", "")
	return sub
}

// devicePanelAnswers is what the panel showed — waiting for needle first — before
// the sign-in was abandoned, for the device flows a test drives with the same
// keys.
func devicePanelAnswers(t *testing.T, sub *fakeSubscription, cfg PromptConfig, keys, needle string) string {
	t.Helper()
	panel, ok := cfg.Selector.(*connectPanel)
	if !ok {
		t.Fatalf("selector = %T, want the terminal panel", cfg.Selector)
	}
	answer := startConnectSetup(t, cfg, sub)
	panel.typeKeys(t, keys)
	shown := waitForSignInPage(t, panel.render, needle)
	got := panel.finish(t, answer)
	if got.ok {
		t.Fatal("the abandoned sign-in saved a configuration")
	}
	if text := transcriptText(panel.render); text != "" {
		t.Fatalf("the sign-in wrote into the transcript:\n%s", text)
	}
	return shown
}

// Ark's page is the address, the code and the countdown, and the same flow on a
// machine with no browser is the address and the code alone — never a paste box,
// never a fabricated code, and the browser opens at most once.
func TestConnectSetupPanelArkPageAcrossMachines(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		sub := volcengineLike()
		opened := browserMachine(t)
		sub.panelLogin = newPanelLogin("https://signin.volcengine.com/device?user_code=ABCD-1234", "ABCD-1234")
		sub.panelLogin.expires = time.Now().Add(10 * time.Minute)
		panel := newConnectPanel(t, 100, 40)
		cfg := setupTestConfig(t, panel)
		cfg.Output = panel.render.OutputWriter()
		// The confirmation page this sign-in asks first also says "Sign in with
		// Volcengine Ark", so the needle is a line only the page after it draws.
		shown := devicePanelAnswers(t, sub, cfg, "y\r", "If it did not open, visit:")
		for _, want := range []string{
			"Sign in with Volcengine Ark", "Opening your browser…",
			"https://signin.volcengine.com/device?user_code=ABCD-1234", "Code: ABCD-1234",
			"Waiting for you to confirm in the browser expires in ",
		} {
			if !strings.Contains(shown, want) {
				t.Fatalf("panel = %q, want it to carry %q", shown, want)
			}
		}
		if strings.Contains(shown, "Paste callback") {
			t.Fatalf("panel = %q, a device flow asks for no pasted address", shown)
		}
		if len(*opened) != 1 {
			t.Fatalf("opened %v, want the page opened once", *opened)
		}
	})
	t.Run("headless", func(t *testing.T) {
		sub := volcengineLike()
		opened := headlessMachine(t)
		sub.panelLogin = newPanelLogin("https://signin.volcengine.com/device?user_code=ABCD-1234", "ABCD-1234")
		sub.panelLogin.expires = time.Now().Add(10 * time.Minute)
		panel := newConnectPanel(t, 100, 40)
		cfg := setupTestConfig(t, panel)
		cfg.Output = panel.render.OutputWriter()
		shown := devicePanelAnswers(t, sub, cfg, "y\r", "Open this URL on any device:")
		for _, want := range []string{
			"Open this URL on any device: https://signin.volcengine.com/device?user_code=ABCD-1234",
			"Code: ABCD-1234", "Waiting for you to confirm expires in ",
		} {
			if !strings.Contains(shown, want) {
				t.Fatalf("panel = %q, want it to carry %q", shown, want)
			}
		}
		for _, unwanted := range []string{"Opening your browser", "Paste callback"} {
			if strings.Contains(shown, unwanted) {
				t.Fatalf("panel = %q, want no %q on a machine with no browser", shown, unwanted)
			}
		}
		if len(*opened) != 0 {
			t.Fatalf("opened %v, want no browser on a remote machine", *opened)
		}
	})
}

// A plugin's device sign-in issues no code, so its page shows none and asks for
// none: the user confirms in the browser and the flow finishes on its own.
func TestConnectSetupPanelNoCodeDeviceAsksForNoCode(t *testing.T) {
	sub := noCodeDeviceLike()
	browserMachine(t)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	// The confirmation page also says "Sign in with WorkBuddy", so the needle is
	// the address this fixture publishes, which only the page after it carries.
	shown := devicePanelAnswers(t, sub, cfg, "y\r", "https://plugin.example.test/authorize")
	if !strings.Contains(shown, "https://plugin.example.test/authorize") {
		t.Fatalf("panel = %q, want the address to open", shown)
	}
	for _, unwanted := range []string{"Code:", "enter this code", "confirm the code", "Paste callback"} {
		if strings.Contains(shown, unwanted) {
			t.Fatalf("panel = %q, want no %q without a code", shown, unwanted)
		}
	}
	if !strings.Contains(shown, "Waiting for you to finish signing in…") {
		t.Fatalf("panel = %q, want the code-neutral wait", shown)
	}
}

// A browser callback's panel carries the title, the address and the wait, and it
// finishes without a key press: the callback is the flow's own news.
func TestConnectSetupPanelBrowserCallbackFinishesWithoutAKey(t *testing.T) {
	sub := chatGPTLike()
	opened := browserMachine(t)
	sub.panelLogin = newPanelLogin("https://auth.openai.com/authorize?state=synthetic", "")
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	answer := startConnectSetup(t, cfg, sub)
	panel.typeKeys(t, "y\r")

	shown := waitForSignInPage(t, panel.render, "auth.openai.com")
	for _, want := range []string{
		"Sign in with ChatGPT", "Opening your browser…", "If it did not open, visit: https://auth.openai.com/authorize?state=synthetic",
		"Waiting for you to finish signing in…",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("panel = %q, want it to carry %q", shown, want)
		}
	}
	for _, unwanted := range []string{"Code:", "127.0.0.1", "expires in"} {
		if strings.Contains(shown, unwanted) {
			t.Fatalf("panel = %q, want no invented %q", shown, unwanted)
		}
	}
	// The browser finishes; no key is pressed for the sign-in itself, and the
	// wizard carries on to the models the account unlocked.
	sub.panelLogin.release <- nil
	models := waitForPanelText(panel.render, "Choose the models to add")
	if !strings.Contains(models, "ChatGPT") {
		t.Fatalf("models page = %q, want the sign-in carried on to it", models)
	}
	if text := transcriptText(panel.render); text != "" {
		t.Fatalf("the sign-in wrote into the transcript:\n%s", text)
	}
	panel.finish(t, answer)
	if len(*opened) != 1 || (*opened)[0] != "https://auth.openai.com/authorize?state=synthetic" {
		t.Fatalf("opened %v, want the page opened once", *opened)
	}
}

// A browser this machine could not open leaves the address usable: the failure is
// said on the page, whether it comes back at once or after the fact.
func TestConnectSetupPanelBrowserOpenFailureStaysInThePanel(t *testing.T) {
	cases := []struct {
		name string
		open func(url string, report func(error)) error
	}{
		{"sync", func(string, func(error)) error { return errors.New("no handler for https") }},
		{"async", func(_ string, report func(error)) error {
			report(errors.New("launch failed"))
			return nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sub := openCodeLike()
			previousOpener, previousBrowser := browserOpener, localBrowser
			browserOpener, localBrowser = tc.open, func() bool { return true }
			t.Cleanup(func() { browserOpener, localBrowser = previousOpener, previousBrowser })
			sub.panelLogin = newPanelLogin("https://opencode.ai/auth", "QK7M-2PLX")
			panel := newConnectPanel(t, 100, 40)
			cfg := setupTestConfig(t, panel)
			cfg.Output = panel.render.OutputWriter()
			shown := devicePanelAnswers(t, sub, cfg, "y\r", "Could not open your browser; the link above still works.")
			if !strings.Contains(shown, "Could not open your browser; the link above still works.") {
				t.Fatalf("panel = %q, want the failure said on the page", shown)
			}
			if !strings.Contains(shown, "https://opencode.ai/auth") {
				t.Fatalf("panel = %q, want the address still usable", shown)
			}
		})
	}
}

// A sign-in whose address has not arrived yet says so, and the person can leave
// at once: the page must not first block for the address.
func TestConnectSetupPanelPreparingPageCanBeLeftAtOnce(t *testing.T) {
	sub := openCodeLike()
	browserMachine(t)
	sub.panelLogin = newPanelLogin("", "")
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	answer := startConnectSetup(t, cfg, sub)
	panel.typeKeys(t, "y\r")
	shown := waitForSignInPage(t, panel.render, "Preparing sign-in…")
	if !strings.Contains(shown, "Sign in with OpenCode") {
		t.Fatalf("panel = %q, want the title before the flow names an address", shown)
	}
	if strings.Contains(shown, "Code:") {
		t.Fatalf("panel = %q, want no empty code", shown)
	}
	// Esc leaves at once: the page is not held behind the wait for an address.
	started := time.Now()
	panel.typeKeys(t, "\x1b")
	panel.keys.Close()
	select {
	case <-answer:
	case <-time.After(5 * time.Second):
		t.Fatal("the page could not be left while the address was missing")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("leaving the page took %v, want at once", elapsed)
	}
}

// An address and a code that arrive after the page opened are painted in place:
// the page does not have to be reopened, and the browser is opened once.
func TestConnectSetupPanelLateAddressRepaintsInPlace(t *testing.T) {
	sub := openCodeLike()
	opened := browserMachine(t)
	sub.panelLogin = newPanelLogin("", "")
	sub.panelLogin.expires = time.Now().Add(9*time.Minute + 41*time.Second)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	answer := startConnectSetup(t, cfg, sub)
	panel.typeKeys(t, "y\r")
	waitForSignInPage(t, panel.render, "Preparing sign-in…")

	sub.panelLogin.publish("https://opencode.ai/auth", "QK7M-2PLX")
	shown := waitForSignInPage(t, panel.render, "QK7M-2PLX")
	if !strings.Contains(shown, "Code: QK7M-2PLX") || !strings.Contains(shown, "expires in ") {
		t.Fatalf("panel = %q, want the late code and its countdown", shown)
	}
	got := panel.finish(t, answer)
	if got.ok {
		t.Fatal("the abandoned sign-in saved a configuration")
	}
	if len(*opened) != 1 {
		t.Fatalf("opened %v, want exactly one browser for one sign-in", *opened)
	}
	if text := transcriptText(panel.render); text != "" {
		t.Fatalf("the sign-in wrote into the transcript:\n%s", text)
	}
}

// A login this machine already holds never starts a flow: the run starts on
// the models page, and neither a sign-in page nor an account page is painted.
func TestConnectSetupPanelSignedInLoginSkipsTheSignIn(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	browserMachine(t)
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	sub.provisionFn = func(call int) error {
		if call == 1 {
			return errors.New("the console refused the write")
		}
		return nil
	}
	sub.panelLogin = newPanelLogin("https://opencode.ai/auth", "QK7M-2PLX")
	answer := startConnectSetup(t, cfg, sub)
	// The starting page is the models page; nothing is painted before it.
	models := waitForPanelText(panel.render, "Choose the models to add")
	if strings.Contains(models, "Sign in with") {
		t.Fatalf("panel = %q, want no sign-in page for a login this machine holds", models)
	}
	panel.finish(t, answer)
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d, want a login this machine holds to be reused", sub.startCalls)
	}
	if text := transcriptText(panel.render); strings.Contains(text, "Sign in with") {
		t.Fatalf("transcript = %q, want no sign-in page for a held login", text)
	}
}

// A refused listing is retried on the saved login, and its page is released first:
// the retry is the existing confirmation, not a second sign-in.
func TestConnectSetupPanelFetchRetryReusesTheLogin(t *testing.T) {
	sub := openCodeLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	browserMachine(t)
	sub.offersFn = func(call int) ([]subscription.Offer, error) {
		if call == 1 {
			return nil, errors.New("fetch models: http 429")
		}
		return openCodeLike().offers, nil
	}
	panel := newConnectPanel(t, 100, 40)
	cfg := setupTestConfig(t, panel)
	cfg.Output = panel.render.OutputWriter()
	answer := startConnectSetup(t, cfg, sub)
	waitForPanelText(panel.render, "Fetching this account's available models")
	// The failure releases the fetch page and asks the retry question.
	waitForPanelText(panel.render, "Retry without signing in again?")
	panel.typeKeys(t, "y")
	waitForPanelText(panel.render, "Choose the models to add")
	panel.finish(t, answer)
	if sub.startCalls != 0 {
		t.Fatalf("sign-ins = %d, want the retry to reuse the saved login", sub.startCalls)
	}
	if sub.offerCalls != 2 {
		t.Fatalf("listing calls = %d, want exactly one retry", sub.offerCalls)
	}
	if text := transcriptText(panel.render); text != "" {
		t.Fatalf("transcript = %q, want the fetch state kept out of it", text)
	}
}

// installEffortTestCatalog pins the catalog to the models the default-effort
// page's cases need: one with discrete levels and no off switch, one that can
// turn thinking off, one a source lists nothing for, and — for the custom form —
// one whose levels only survive on a protocol that can send them.
func installEffortTestCatalog(t *testing.T) {
	t.Helper()
	// quiet-model carries no reasoning_options field at all: the catalog
	// answers for the model without naming levels — a hit, and known-nothing.
	cat, err := llm.Parse([]byte(`{
		"openai/levels-model": {"id": "openai/levels-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}]},
		"openai/off-model": {"id": "openai/off-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["none", "low", "medium"]}]},
		"openai/toggle-model": {"id": "openai/toggle-model", "reasoning": true,
			"reasoning_options": []},
		"openai/quiet-model": {"id": "openai/quiet-model", "reasoning": true},
		"qodercn/off-model": {"id": "qodercn/off-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["none", "low", "medium"]}]},
		"qodercn/levels-model": {"id": "qodercn/levels-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}]},
		"custom/messages-model": {"id": "custom/messages-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["none", "minimal", "low", "medium"]}]},
		"anthropic/claude-off-model": {"id": "anthropic/claude-off-model", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["none", "low", "high"]}]}
	}`))
	if err != nil {
		t.Fatalf("parse effort test catalog: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() { llm.SetGlobalCatalogForTest(cat) })
	stubProviderModelsFromCatalog(t)
}

// registerQoderCNLoginBacked registers a qodercn provider factory the way a
// subscription plugin does, so its rows count as login-backed
// (llm.LoginBackedProvider): the account's live answer, read even where the
// catalog knows the model. The registration answers this test alone — the
// cleanup removes it, so a later test does not see qodercn as login-backed
// only because this one ran first.
func registerQoderCNLoginBacked(t *testing.T) {
	t.Helper()
	llm.RegisterProviderFactory("qodercn", func(llm.ProviderLLMRequest) (llm.LLM, error) {
		return nil, nil
	})
	t.Cleanup(func() { llm.UnregisterProviderFactory("qodercn") })
}

// readRow reads one stored model row back from the setup's own database: the
// row is the proof a save landed, not the options it was given.
func readRow(t *testing.T, cfg PromptConfig, id string) state.LLMModel {
	t.Helper()
	db, err := process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	defer db.Close()
	row, err := (&state.LLMModelStore{DB: db}).Get(context.Background(), id)
	if err != nil {
		t.Fatalf("read row %q: %v", id, err)
	}
	return row
}

// seedEffortRow writes the row an earlier configuration would have left.
func seedEffortRow(t *testing.T, cfg PromptConfig, in process.LLMModelInput) {
	t.Helper()
	db, err := process.StateDB(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath})
	if err != nil {
		t.Fatalf("open state database: %v", err)
	}
	defer db.Close()
	if _, err := process.UpsertLLMModel(context.Background(), db, in); err != nil {
		t.Fatalf("seed the row: %v", err)
	}
}

// apiKeyEffortSetup is the API-key group standing on its model page: the
// provider, the model and the endpoint a save would write.
func apiKeyEffortSetup(cfg PromptConfig, provider, model, baseURL string) *llmSetup {
	setup := newLLMSetup(cfg)
	setup.choice = providerChoice{Label: provider + " API key", Provider: provider, DefaultBaseURL: baseURL, SupportsAPIPath: true}
	setup.model, setup.baseURL = model, baseURL
	return setup
}

// subscriptionEffortSetup is the sign-in group with one model chosen from its
// listing.
func subscriptionEffortSetup(t *testing.T, cfg PromptConfig, offer subscription.Offer) *llmSetup {
	t.Helper()
	sub := &fakeSubscription{
		id: "chatgpt", label: "ChatGPT",
		check:  turn.SignInCheck{State: turn.SignInUsable},
		offers: []subscription.Offer{offer},
	}
	withSubscriptions(t, sub)
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.offers = []subscription.Offer{offer}
	setup.selectedOfferIdx = 0
	return setup
}

// The page every group with a level to pick passes (plan 311): its list is what
// the model can actually be given — no entry for "the provider decides" (owner
// 2026-12-03) — and its cursor is the truth already stored for that model and
// endpoint, else the level the row is configured with, else the one nearest to
// medium.
func TestConnectDefaultEffortDefaultSelection(t *testing.T) {
	installEffortTestCatalog(t)

	// The page answers with the label it was scripted, and the setup records
	// the wire id behind it.
	answer := func(t *testing.T, setup *llmSetup, label string) {
		t.Helper()
		selector := setup.cfg.Selector.(*fakeSelector)
		selector.selects = append(selector.selects, label)
		if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
			t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
		}
	}

	t.Run("a fresh row starts on the nearest level to medium", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "medium")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"low", "medium", "high"}) {
			t.Fatalf("options = %#v", got)
		}
		if got := selector.selectDefaults[0]; got != "medium" {
			t.Fatalf("cursor = %q, want the level nearest to medium", got)
		}
		if !strings.HasPrefix(selector.selectLabels[0], "Default reasoning effort\nChoose the default for openai/levels-model.") {
			t.Fatalf("title = %q", selector.selectLabels[0])
		}
		// The page answered for this model: the save writes the level, not an
		// empty "the provider decides".
		if !setup.effortAnswered || setup.defaultEffort != "medium" {
			t.Fatalf("answer = %q answered=%t", setup.defaultEffort, setup.effortAnswered)
		}
		if setup.effortIdentity != setup.effortTargetFor().key() {
			t.Fatalf("answer identity = %q, want the model's", setup.effortIdentity)
		}
	})

	t.Run("the row's params effort is where the page opens", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		params := `{"reasoning":{"effort":"high"}}`
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "levels-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), ParamsJSON: &params,
		})
		setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "medium")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectDefaults[0]; got != "high" {
			t.Fatalf("cursor = %q, want the stored effort", got)
		}
		if setup.defaultEffort != "medium" {
			t.Fatalf("answer = %q, want medium", setup.defaultEffort)
		}
	})

	t.Run("a stored effort the model no longer offers falls back with a note", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		params := `{"reasoning":{"effort":"xhigh"}}`
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "levels-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), ParamsJSON: &params,
		})
		setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "medium")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectDefaults[0]; got != "medium" {
			t.Fatalf("cursor = %q, want the level nearest to medium", got)
		}
		if title := selector.selectLabels[0]; !strings.Contains(title, "xhigh is no longer available for this model") {
			t.Fatalf("title = %q, want the note about the stale level", title)
		}
	})

	t.Run("the row's own default effort is read when its params name none", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "levels-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapDefaultEffort: strPtrTUI("low"),
		})
		setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "low")
		if got := cfg.Selector.(*fakeSelector).selectDefaults[0]; got != "low" {
			t.Fatalf("cursor = %q, want the row's default effort", got)
		}
	})

	t.Run("stepping back shows this flow's own answer", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "high")
		answer(t, setup, "high")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectDefaults[1]; got != "high" {
			t.Fatalf("cursor on the page shown again = %q, want this flow's answer", got)
		}
	})

	t.Run("picking the off switch records none", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := apiKeyEffortSetup(cfg, "openai", "off-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "none")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "medium"}) {
			t.Fatalf("options = %#v, want the off switch first", got)
		}
		if setup.defaultEffort != "none" {
			t.Fatalf("answer = %q, want none", setup.defaultEffort)
		}
	})

	t.Run("a catalog-known model keeps the catalog's none, not the row's legacy no", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		off := false
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "off-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapReasoningOff: &off,
		})
		setup := apiKeyEffortSetup(cfg, "openai", "off-model", "https://api.openai.com/v1")
		defer setup.closeState()
		answer(t, setup, "low")
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "medium"}) {
			t.Fatalf("options = %#v, want the catalog's own none; the row's legacy no is not read", got)
		}
	})

	t.Run("a login-backed row's own levels still outrank the catalog's", func(t *testing.T) {
		registerQoderCNLoginBacked(t)
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "qodercn", Model: "levels-model", BaseURL: "https://gateway.qoder.com.cn",
			APIKey: strPtrTUI("sk-live"), CapEfforts: &[]string{"low", "high"},
		})
		setup := apiKeyEffortSetup(cfg, "qodercn", "levels-model", "https://gateway.qoder.com.cn")
		defer setup.closeState()
		answer(t, setup, "high")
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"low", "high"}) {
			t.Fatalf("options = %#v, want the login-backed row's own levels", got)
		}
	})

	t.Run("a catalog hit that declares no levels ignores the row's hand-ticked ones", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "quiet-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapEfforts: &[]string{"low", "high"},
		})
		setup := apiKeyEffortSetup(cfg, "openai", "quiet-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if setup.offersEffortPage() {
			t.Fatal("a catalog hit with no levels must not open the level page on the row's ticks")
		}
		if slices.Contains(setup.flowPages(), setupPageEffort) {
			t.Fatalf("flowPages = %v, want no effort page", setup.flowPages())
		}
	})

	t.Run("a model the catalog does not know keeps the row's hand-ticked levels", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "never-listed-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapEfforts: &[]string{"low", "high"},
		})
		setup := apiKeyEffortSetup(cfg, "openai", "never-listed-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
			t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
		}
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"low", "high"}) {
			t.Fatalf("options = %#v, want the row's hand-ticked levels", got)
		}
	})

	t.Run("a model nothing lists gets no page at all", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := apiKeyEffortSetup(cfg, "openai", "toggle-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if setup.offersEffortPage() {
			t.Fatal("a model with no level must not open the page")
		}
		if slices.Contains(setup.flowPages(), setupPageEffort) {
			t.Fatalf("flowPages = %v, want no effort page", setup.flowPages())
		}
	})

	t.Run("a custom model on Messages is offered only what that client sends", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := newLLMSetup(cfg)
		setup.setChoice(customChoice())
		setup.model, setup.baseURL = "messages-model", "https://api.example.test"
		setup.apiPath = appcfg.APIPathAnthropicMessages
		defer setup.closeState()
		answer(t, setup, "low")
		selector := cfg.Selector.(*fakeSelector)
		// The catalog names none and minimal; the Messages client sends
		// neither minimal nor a level outside its set, none it sends as no
		// effort parameter at all.
		if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "medium"}) {
			t.Fatalf("options = %#v", got)
		}
		if !strings.Contains(selector.selectLabels[0], "Choose the default for custom/messages-model.") {
			t.Fatalf("title = %q, want the row's own provider", selector.selectLabels[0])
		}
	})

	t.Run("an anthropic model that can turn thinking off gets the off switch", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := apiKeyEffortSetup(cfg, "anthropic", "claude-off-model", "https://api.anthropic.com")
		defer setup.closeState()
		answer(t, setup, "high")
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "high"}) {
			t.Fatalf("options = %#v, want the off switch first for the Messages client", got)
		}
	})

	t.Run("a new subscription row opens on the listing's own default", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		setup := subscriptionEffortSetup(t, cfg, subscription.Offer{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-future",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses",
			Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium",
		})
		defer setup.closeState()
		answer(t, setup, "high")
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.selectDefaults[0]; got != "medium" {
			t.Fatalf("cursor = %q, want the listing's default", got)
		}
		if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"low", "medium", "high"}) {
			t.Fatalf("options = %#v", got)
		}
	})

	t.Run("a row this install already holds with no level of its own opens on the listing's default", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "chatgpt", Model: "gpt-future", BaseURL: openai.CodexBaseURL, APIPath: "/responses",
		})
		setup := subscriptionEffortSetup(t, cfg, subscription.Offer{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-future",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses",
			Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium",
		})
		defer setup.closeState()
		answer(t, setup, "high")
		if got := cfg.Selector.(*fakeSelector).selectDefaults[0]; got != "medium" {
			t.Fatalf("cursor = %q, want the listing's default", got)
		}
	})
}

// A model with nothing to pick has no level page at all (owner 2026-12-03: 无档位
// 时不显示该字段，不算必选): the flow skips it, and the pages after it keep their
// order — the two token-limit pages for a model reached with a key (plan 551),
// then the connection test and the authorization.
func TestConfigureEffortPageSkipsWhenTheModelWithNoLevels(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := newLLMSetup(cfg)
	setup.setChoice(customChoice())
	setup.model, setup.baseURL = "nothing-documents-this", "https://api.example.test"
	// The capability page was answered and declared nothing at all.
	setup.efforts, setup.offDeclared, setup.thinkingAnswered = nil, false, true
	defer setup.closeState()

	pages := setup.flowPages()
	if slices.Contains(pages, setupPageEffort) {
		t.Fatalf("flowPages = %v, want no level page for a model with nothing to pick", pages)
	}
	if got, want := pageAfterEffort(pages), setupPageContextWindow; got != want {
		t.Fatalf("pageAfterEffort = %d, want the custom form's context-window page %d", got, want)
	}

	// The same for an API-key model nothing describes: the level page is gone,
	// so the review's "Change endpoint…" goes on to the context-window page.
	keyed := apiKeyEffortSetup(setupTestConfig(t, &fakeSelector{}), "openai", "not-a-model", "https://api.openai.com/v1")
	defer keyed.closeState()
	if slices.Contains(keyed.flowPages(), setupPageEffort) {
		t.Fatalf("flowPages = %v, want no level page", keyed.flowPages())
	}
	if got, want := pageAfterEffort(keyed.flowPages()), setupPageContextWindow; got != want {
		t.Fatalf("pageAfterEffort = %d, want the context-window page %d", got, want)
	}
}

// Changing the endpoint on the review asks the level again, because a different
// endpoint is a different model row and the level belongs to it (plan 311): the
// answer given for the old endpoint is not kept.
func TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels(t *testing.T) {
	installEffortTestCatalog(t)
	selector := &fakeSelector{
		selects: []string{"OpenAI", "levels-model", "high", subagentsNo, "low", subagentsYes},
		// key; first Context and Max Input defaults; Base URL and API path in
		// editEndpoint; then Context and Max Input again on the new endpoint.
		inputs:   []string{"sk-live", "", "", "https://api2.openai.com/v1", "", "", ""},
		confirms: []bool{false, false}, // no connection test, before or after the endpoint moves
		reviews:  []string{"Change endpoint…"},
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if got := strings.Count(strings.Join(selector.selectLabels, "\n"), "Default reasoning effort"); got != 2 {
		t.Fatalf("level pages = %d, want the page asked again after the endpoint moved", got)
	}
	if got := strings.Count(strings.Join(selector.inputLabels, "\n"), "Context window\n"); got != 2 {
		t.Fatalf("context window Input pages = %d, want the page asked again after the endpoint moved: %v", got, selector.inputLabels)
	}
	if got := strings.Count(strings.Join(selector.inputLabels, "\n"), "Max output\n"); got != 2 {
		t.Fatalf("max output Input pages = %d, want the page asked again after the endpoint moved: %v", got, selector.inputLabels)
	}
	if got := strings.Count(strings.Join(selector.selectLabels, "\n"), "Model\n"); got != 1 {
		t.Fatalf("the model page was visited again, want only the level page re-asked: %v", selector.selectLabels)
	}
	if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "low" {
		t.Fatalf("cap default = %v, want the answer given for the new endpoint", opts.CapDefaultEffort)
	}
}

// Stepping back from the level page to a model that cannot take a level saves
// nothing for it: the flow never keeps the answer given for the model the person
// stepped away from, in the review, in the probe or in the save (owner
// 2026-12-03).
func TestConfigureEffortPageSkippedLeaksNoStaleAnswer(t *testing.T) {
	installEffortTestCatalog(t)
	selector := &effortBackSelector{
		fakeSelector: fakeSelector{
			// toggle-model is the row the catalog lists with no levels at all.
			selects:  []string{"OpenAI", "levels-model", "toggle-model", subagentsNo},
			inputs:   []string{"sk-live"},
			confirms: []bool{false}, // no connection test
		},
		backAt: map[string]int{"Default reasoning effort": 1},
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "toggle-model" {
		t.Fatalf("model = %q, want the model the page was stepped back to", opts.Model)
	}
	if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "" {
		t.Fatalf("cap default = %v, want no level for a model without one", opts.CapDefaultEffort)
	}
	fact := ""
	for _, f := range selector.reviewFacts[len(selector.reviewFacts)-1] {
		if f.Label == "Default reasoning effort" {
			fact = f.Value
		}
	}
	if fact != "default" {
		t.Fatalf("review level = %q, want the word for a row that configures none", fact)
	}

	// The connection probe reads the same answer.
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := apiKeyEffortSetup(cfg, "openai", "levels-model", "https://api.openai.com/v1")
	defer setup.closeState()
	setup.defaultEffort, setup.effortAnswered, setup.effortIdentity = "high", true, setup.effortTargetFor().key()
	setup.model = "toggle-model"
	params, err := setup.probeParams()
	if err != nil {
		t.Fatalf("probeParams: %v", err)
	}
	if params != nil && strings.Contains(*params, "effort") {
		t.Fatalf("probe params = %q, want no effort for a model without levels", *params)
	}
}

// With no medium on the scale, the page opens on the level nearest to it — the
// next one up before the ones below (turn.PreselectedEffort).
func TestConfigureEffortPageOpensOnTheNearestToMedium(t *testing.T) {
	installEffortTestCatalog(t)
	cfg := setupTestConfig(t, &fakeSelector{})
	// The Messages client drops "minimal"; "none" it sends as no effort
	// parameter at all, so this row offers none, low and high.
	setup := apiKeyEffortSetup(cfg, "anthropic", "claude-off-model", "https://api.anthropic.com")
	defer setup.closeState()
	if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
		t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
	}
	selector := cfg.Selector.(*fakeSelector)
	if got := selector.selectDefaults[0]; got != "high" {
		t.Fatalf("cursor = %q, want the level nearest to medium", got)
	}
	if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "high"}) {
		t.Fatalf("options = %#v", got)
	}
}

// strPtrTUI is one string's pointer, for the inputs that take an optional value.
func strPtrTUI(value string) *string { return &value }

// boolPtrTUI is one bool's pointer, for the declarations a listing may name.
func boolPtrTUI(value bool) *bool { return &value }

// stubLLMProbeInput records the request the connection test would send, so a
// test can prove which level actually travels on the wire.
func stubLLMProbeInput(t *testing.T) *[]process.LLMModelInput {
	t.Helper()
	inputs := []process.LLMModelInput{}
	previous := probeLLMModel
	probeLLMModel = func(_ context.Context, in process.LLMModelInput) error {
		inputs = append(inputs, in)
		return nil
	}
	t.Cleanup(func() { probeLLMModel = previous })
	return &inputs
}

// effortBackSelector steps back from any page whose title it names — the
// default-effort page included, which the older backtrackSelector only drove for
// the authorization page.
type effortBackSelector struct {
	fakeSelector
	backAt map[string]int
	pages  []string
}

func (s *effortBackSelector) remember(label string) bool {
	title, _, _ := strings.Cut(label, "\n")
	s.pages = append(s.pages, title)
	if s.backAt[title] > 0 {
		s.backAt[title]--
		return true
	}
	return false
}

func (s *effortBackSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	if s.remember(label) {
		return "", false, nil
	}
	return s.fakeSelector.Select(label, options, defaultOption)
}

func (s *effortBackSelector) Input(label string, defaultValue string) (string, bool, error) {
	if s.remember(label) {
		return "", false, nil
	}
	return s.fakeSelector.Input(label, defaultValue)
}

func (s *effortBackSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if s.remember(label) {
		return -1, false, nil
	}
	return s.fakeSelector.SelectRich(label, items, defaultIdx)
}

// SelectRichTabbed is the tabbed spelling selectRichTabbed prefers; it has to
// come back through this selector's own step-back.
func (s *effortBackSelector) SelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error) {
	return s.SelectRich(label, items, opts.DefaultIdx)
}

func (s *effortBackSelector) MultiSelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	if s.remember(label) {
		return nil, false, nil
	}
	return s.fakeSelector.MultiSelectRichTabbed(label, items, opts)
}

// Every group passes the one default-effort page (plan 311) when its model has a
// level to pick: a subscription's single model, a provider reached with a key,
// and the custom form whose capability page stays a multi-select. The page's list
// is what the model can be given — the off switch only where the model can turn
// thinking off *and* the client can send it — with no row standing for "the
// provider decides".
func TestConnectDefaultEffortAllGroups(t *testing.T) {
	installEffortTestCatalog(t)

	t.Run("a subscription passes the page and provisions one row", func(t *testing.T) {
		sub := chatGPTLike()
		sub.offers = []subscription.Offer{{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-offered",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
			Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium",
		}}
		selector := &fakeSelector{
			confirms: []bool{true},
			selects:  []string{"gpt-offered", "high", subagentsNo},
		}
		opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if len(sub.provisioned) != 1 || len(sub.provisioned[0]) != 1 || sub.provisioned[0][0].Model != "gpt-offered" {
			t.Fatalf("provisioned %+v, want exactly the one model chosen", sub.provisioned)
		}
		// The listing's levels are the page's, and it opens on the listing's
		// own default because this row is new.
		if got := selector.selectOptions[1]; !reflect.DeepEqual(got, []string{"low", "medium", "high"}) {
			t.Fatalf("effort page = %#v", got)
		}
		if got := selector.selectDefaults[1]; got != "medium" {
			t.Fatalf("effort cursor = %q, want the listing's default", got)
		}
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "high" {
			t.Fatalf("cap default = %v, want the level the user chose", opts.CapDefaultEffort)
		}
	})

	t.Run("an api key passes the same page and writes no params", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{"OpenAI", "levels-model", "high", subagentsYes},
			inputs:   []string{"sk-live"},
			confirms: []bool{false}, // no connection test
		}
		opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "high" {
			t.Fatalf("cap default = %v, want high", opts.CapDefaultEffort)
		}
		if opts.UpdateParams || opts.ParamsJSON != "" {
			t.Fatalf("params = %q (update=%t), want the save to write none", opts.ParamsJSON, opts.UpdateParams)
		}
		effortPage := false
		for _, label := range selector.selectLabels {
			if strings.HasPrefix(label, "Default reasoning effort\nChoose the default for openai/levels-model.") {
				effortPage = true
			}
		}
		if !effortPage {
			t.Fatalf("pages = %#v, want the default-effort page", selector.selectLabels)
		}
	})

	t.Run("a custom model keeps its capability page and declares the off switch there", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{
			confirms: []bool{false},
			// none, minimal and low: none is the page's first item now (owner
			// 2026-12-05), and its tick is the off switch.
			multiSelects: [][]int{{0, 1, 2}},
			selects:      []string{"none"},
		})
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if !reflect.DeepEqual(opts.CapEfforts, []string{"minimal", "low"}) {
			t.Fatalf("levels = %#v, want the six-level ticks and no none", opts.CapEfforts)
		}
		if opts.CapReasoningOff == nil || !*opts.CapReasoningOff {
			t.Fatalf("reasoning off = %v, want the seventh item's own bool", opts.CapReasoningOff)
		}
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "none" {
			t.Fatalf("cap default = %v, want none", opts.CapDefaultEffort)
		}
		// The capability page is still a multi-select: that is a declaration of
		// what the model takes, not a choice of models.
		labels := cfg.Selector.(*fakeSelector).multiLabels
		if len(labels) == 0 || !strings.HasPrefix(labels[0], "Thinking levels this model supports") {
			t.Fatalf("capability pages = %#v, want the thinking levels page first", labels)
		}
	})

	t.Run("a model with nothing to pick gets no page", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{"OpenAI", "toggle-model", subagentsNo},
			inputs:   []string{"sk-live"},
			confirms: []bool{false}, // no connection test
		}
		opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		for _, label := range selector.selectLabels {
			if strings.HasPrefix(label, "Default reasoning effort") {
				t.Fatalf("a model with no level opened the page: %q", label)
			}
		}
		// The save still states the answer explicitly, and that answer is empty:
		// the row is left with no level of its own.
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "" {
			t.Fatalf("cap default = %v, want the empty level", opts.CapDefaultEffort)
		}
	})

	// The off switch is three states, not a toggle (plan 311): the model must be
	// able to turn thinking off, and the client that serves it must be able to
	// send it.
	for _, tc := range []struct {
		name     string
		provider string
		model    string
		answer   string
		want     []string
	}{
		{
			name: "off-capable on a protocol that sends it", provider: "OpenAI", model: "off-model", answer: "low",
			want: []string{"none", "low", "medium"},
		},
		{
			name: "no off capability", provider: "OpenAI", model: "levels-model", answer: "medium",
			want: []string{"low", "medium", "high"},
		},
		{
			name: "off-capable and the Messages client sends it as no effort at all", provider: "Anthropic", model: "claude-off-model", answer: "high",
			want: []string{"none", "low", "high"},
		},
	} {
		t.Run("off switch: "+tc.name, func(t *testing.T) {
			selector := &fakeSelector{
				selects:  []string{tc.provider, tc.model, tc.answer, subagentsNo},
				inputs:   []string{"sk-live"},
				confirms: []bool{false}, // no connection test
			}
			cfg := setupTestConfig(t, selector)
			if _, ok, err := PromptMainLLMSetup(cfg); err != nil || !ok {
				t.Fatalf("configure err=%v ok=%t", err, ok)
			}
			for i, label := range selector.selectLabels {
				if strings.HasPrefix(label, "Default reasoning effort") {
					if got := selector.selectOptions[i]; !reflect.DeepEqual(got, tc.want) {
						t.Fatalf("effort page = %#v, want %#v", got, tc.want)
					}
					return
				}
			}
			t.Fatalf("pages = %#v, want the default-effort page", selector.selectLabels)
		})
	}
}

// Esc walks back one page at a time and writes nothing: from the level to the
// model (or the custom capability page), from the authorization to the level, and
// from the model list to the sign-ins. Changing what the level belongs to asks it
// again; going back to the same one keeps the answer.
func TestConnectDefaultEffortNavigation(t *testing.T) {
	installEffortTestCatalog(t)

	t.Run("Esc on the level returns to the model page", func(t *testing.T) {
		selector := &effortBackSelector{
			fakeSelector: fakeSelector{
				selects:  []string{"OpenAI", "levels-model"},
				inputs:   []string{"sk-live"},
				confirms: []bool{false}, // no connection test
			},
			backAt: map[string]int{"Default reasoning effort": 1},
		}
		cfg := setupTestConfig(t, selector)
		if _, _, err := PromptMainLLMSetup(cfg); err != nil {
			t.Fatalf("configure: %v", err)
		}
		if got := strings.Join(selector.pages, " → "); !strings.Contains(got, "Model → Default reasoning effort → Model") {
			t.Fatalf("pages = %s, want the level's Esc to land on the model page", got)
		}
	})

	t.Run("Esc on a subscription's level returns to the model list and writes nothing", func(t *testing.T) {
		sub := chatGPTLike()
		// A listing that names levels, so the page is part of this flow.
		sub.offers[0].Efforts = []string{"low", "medium", "high"}
		selector := &effortBackSelector{
			fakeSelector: fakeSelector{confirms: []bool{true}, selects: []string{"gpt-future"}},
			backAt:       map[string]int{"Default reasoning effort": 1},
		}
		cfg := setupTestConfig(t, selector)
		opts, ok, err := runSubscriptionSetup(t, cfg, sub)
		if err != nil {
			t.Fatalf("configure: %v", err)
		}
		if ok || opts.Provider != "" {
			t.Fatalf("ok=%t options=%+v, Esc writes nothing", ok, opts)
		}
		if len(sub.provisioned) != 0 {
			t.Fatalf("provisioned %+v, nothing is written before the review", sub.provisioned)
		}
		if got := strings.Join(selector.pages, " → "); !strings.Contains(got, "ChatGPT → Default reasoning effort → ChatGPT") {
			t.Fatalf("pages = %s, want the level's Esc to land on the model list", got)
		}
	})

	t.Run("a custom model's level Esc goes to the capability page", func(t *testing.T) {
		selector := &effortBackSelector{
			fakeSelector: fakeSelector{
				confirms:     []bool{false},
				multiSelects: [][]int{{2}},
				selects:      []string{"Custom model", "OpenAI Chat Completions"},
				inputs:       []string{"https://api.example.com/v1", "sk-vendor", "gpt-4o-vendor", ""},
			},
			backAt: map[string]int{"Default reasoning effort": 1},
		}
		cfg := setupTestConfig(t, selector)
		if _, _, err := PromptMainLLMSetup(cfg); err != nil {
			t.Fatalf("configure: %v", err)
		}
		pages := strings.Join(selector.pages, " → ")
		if !strings.Contains(pages, "Default reasoning effort → Thinking levels this model supports") {
			t.Fatalf("pages = %s, want the level's Esc to land on the capability page", pages)
		}
	})

	t.Run("changing the model asks the level again with that model's own list", func(t *testing.T) {
		selector := &effortBackSelector{
			fakeSelector: fakeSelector{
				selects:  []string{"OpenAI", "levels-model", "off-model", "none", subagentsNo},
				inputs:   []string{"sk-live"},
				confirms: []bool{false}, // no connection test
			},
			backAt: map[string]int{"Default reasoning effort": 1},
		}
		cfg := setupTestConfig(t, selector)
		opts, ok, err := PromptMainLLMSetup(cfg)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.Model != "off-model" || opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "none" {
			t.Fatalf("options = %+v, want the second model with its own answer", opts)
		}
		// The level was asked twice — once per model — and the page the second
		// model got lists that model's own levels, so nothing from the first
		// travelled. (The first page was stepped back from, so its list is not in
		// the answers the fake recorded.)
		if got := strings.Count(strings.Join(selector.pages, " → "), "Default reasoning effort"); got != 2 {
			t.Fatalf("pages = %s, want the level asked for each model", strings.Join(selector.pages, " → "))
		}
		at := -1
		for i, label := range selector.selectLabels {
			if strings.HasPrefix(label, "Default reasoning effort") {
				at = i
			}
		}
		if at < 0 || !reflect.DeepEqual(selector.selectOptions[at], []string{"none", "low", "medium"}) {
			t.Fatalf("effort page = %#v, want the second model's own list", selector.selectOptions)
		}
		if got := selector.selectDefaults[at]; got != "medium" {
			t.Fatalf("second page cursor = %q, want the fresh model's own default", got)
		}
	})
}

// The subscription's official default is capability data, not the user's answer:
// Provision writes it, and the level the user chose is saved over it by the same
// Execute that stores the authorization (plan 311).
func TestConnectDefaultEffortSubscriptionPersistsAfterExecute(t *testing.T) {
	sub := chatGPTLike()
	sub.offers = []subscription.Offer{{
		Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-official",
		BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
		Efforts: []string{"low", "medium", "high"}, ReasoningOff: boolPtrTUI(false), DefaultEffort: "medium",
	}}
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}

	selector := &fakeSelector{confirms: []bool{true}, selects: []string{"gpt-official", "high", subagentsYes}}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	rep, err := process.Execute(rt(cfg), opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	row := readRow(t, cfg, rep.ModelID)
	if row.CapDefaultEffort != "high" {
		t.Fatalf("cap_default_effort = %q, want the user's level over the official one", row.CapDefaultEffort)
	}
	// The listing's other capabilities, its source and its authorization are all
	// still the row's.
	if row.Source != sub.id || row.SourcePlan != "coding-plan" && row.SourcePlan != "" {
		t.Fatalf("row = %+v, want the sign-in's source kept", row)
	}
	if !reflect.DeepEqual(row.CapEfforts, []string{"low", "medium", "high"}) {
		t.Fatalf("levels = %#v, want the listing's own", row.CapEfforts)
	}
	if row.CapReasoningOff == nil || *row.CapReasoningOff {
		t.Fatalf("reasoning off = %v, want the listing's explicit no", row.CapReasoningOff)
	}
	if !row.SubagentAllowed {
		t.Fatalf("row = %+v, want this flow's authorization", row)
	}

	// A second pass answers the level the user picks, which wins over both the level
	// the row already carried and the listing's official default — the page is the
	// user's answer, and it is always a level (owner 2026-12-03).
	selector = &fakeSelector{confirms: []bool{true}, selects: []string{"gpt-official", "high", subagentsNo}}
	cfg = setupTestConfig(t, selector)
	seedEffortRow(t, cfg, process.LLMModelInput{
		Provider: "chatgpt", Model: "gpt-official", BaseURL: openai.CodexBaseURL, APIPath: "/responses",
		CapDefaultEffort: strPtrTUI("low"),
	})
	opts, ok, err = runSubscriptionSetup(t, cfg, sub)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	rep, err = process.Execute(rt(cfg), opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	row = readRow(t, cfg, rep.ModelID)
	if row.CapDefaultEffort != "high" {
		t.Fatalf("cap_default_effort = %q, want the level the user picked", row.CapDefaultEffort)
	}
	if row.SubagentAllowed {
		t.Fatalf("row = %+v, want the second pass's answer", row)
	}
}

// One flow configures one row, chosen by its index: two models with one display
// name stay separate, the same pair on another endpoint is its own row, and the
// wire id — never the display name — is what gets written.
func TestConnectDefaultEffortUsesSelectedIdentity(t *testing.T) {
	installEffortTestCatalog(t)

	appcfg.ResetProviderPluginsForTest()
	t.Cleanup(appcfg.ResetProviderPluginsForTest)
	appcfg.RegisterProviderPlugin(appcfg.BuiltinProvider{
		ID: "qodercn", Label: "Qoder CN", LabelZH: "Qoder CN", LoginBacked: true,
		Endpoints: []appcfg.ProviderEndpoint{{BaseURL: "https://gateway.qoder.com.cn"}},
	})

	t.Run("two models with one display name stay separate rows", func(t *testing.T) {
		offerA := subscription.Offer{Subscription: "qodercn", Provider: "qodercn", Model: "plan-a-model", Name: "Same Name",
			BaseURL: "https://gateway.qoder.com.cn", APIPath: "/plan-a", PlanLabel: "Plan A", Default: true}
		offerB := subscription.Offer{Subscription: "qodercn", Provider: "qodercn", Model: "plan-b-model", Name: "Same Name",
			BaseURL: "https://gateway.qoder.com.cn", APIPath: "/plan-b", PlanLabel: "Plan B"}
		sub := &fakeSubscription{
			id: "qodercn", label: "Qoder CN",
			check:  turn.SignInCheck{State: turn.SignInUsable},
			offers: []subscription.Offer{offerA, offerB},
		}
		selector := &fakeSelector{selects: []string{"Same Name", subagentsNo}}
		opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		// Both rows are offered under the same name; the one the page picked is
		// the one written, and its own endpoint travels with it.
		if got := selector.selectOptions[0]; !reflect.DeepEqual(got, []string{"Same Name", "Same Name"}) {
			t.Fatalf("offer rows = %#v", got)
		}
		if opts.Model != "plan-a-model" || opts.APIPath != "/plan-a" {
			t.Fatalf("options = %+v, want the row the page opened on", opts)
		}

		// A listing that names only the other plan writes that plan's endpoint:
		// the name is not what identifies the row.
		onlyB := &fakeSubscription{
			id: "qodercn", label: "Qoder CN",
			check:  turn.SignInCheck{State: turn.SignInUsable},
			offers: []subscription.Offer{offerB},
		}
		selector = &fakeSelector{selects: []string{"Same Name", subagentsNo}}
		opts, ok, err = runSubscriptionSetup(t, setupTestConfig(t, selector), onlyB)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.Model != "plan-b-model" || opts.APIPath != "/plan-b" {
			t.Fatalf("options = %+v, want the other plan's row", opts)
		}
	})

	t.Run("the same pair on another endpoint keeps its own answer", func(t *testing.T) {
		sub := &fakeSubscription{
			id: "qodercn", label: "Qoder CN",
			check: turn.SignInCheck{State: turn.SignInUsable},
			offers: []subscription.Offer{
				{Subscription: "qodercn", Provider: "qodercn", Model: "shared-model",
					BaseURL: "https://gateway.qoder.com.cn", APIPath: "/primary", PlanLabel: "Plan A", Default: true},
				{Subscription: "qodercn", Provider: "qodercn", Model: "shared-model",
					BaseURL: "https://gateway.qoder.com.cn", APIPath: "/mirror", PlanLabel: "Plan B"},
			},
		}
		withSubscriptions(t, sub)
		cfg := setupTestConfig(t, &fakeSelector{selects: []string{"shared-model"}})
		// The mirror row already exists with its own default; the primary one does
		// not.
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "qodercn", Model: "shared-model", BaseURL: "https://gateway.qoder.com.cn",
			APIPath: "/mirror", CapEfforts: &[]string{"low", "high"}, CapDefaultEffort: strPtrTUI("low"),
		})
		selector := cfg.Selector.(*fakeSelector)
		selector.selects = []string{"shared-model"}
		setup := newLLMSetup(cfg)
		setup.setChoice(subscriptionChoice(sub))
		setup.offers = sub.offers
		setup.page = setupPageOffers
		setup.selectedOfferIdx = -1
		if ok, err := setup.pickOffers(); err != nil || !ok {
			t.Fatalf("pickOffers ok=%t err=%v", ok, err)
		}
		// The page opened on the row this install already holds (the mirror).
		if got := selector.selectDefaults[0]; got != "shared-model" {
			t.Fatalf("open row = %q", got)
		}
		setup.selectedOfferIdx = 1
		if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
			t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
		}
		if got := selector.selectDefaults[1]; got != "low" {
			t.Fatalf("effort cursor = %q, want the mirror row's own level", got)
		}
		// The primary row is a different model row: it has no levels of its own,
		// so it gets no page, and the mirror's answer never travels with it.
		setup.selectedOfferIdx = 0
		if setup.offersEffortPage() {
			t.Fatal("the primary row has no levels, want no effort page")
		}
		if got := setup.answeredEffort(); got != "" {
			t.Fatalf("answer = %q, want the mirror row's level to stay on the mirror", got)
		}
		setup.closeState()
	})

	t.Run("the wire id is written, not the vendor's name", func(t *testing.T) {
		sub := qoderCNLike()
		selector := &fakeSelector{selects: []string{"Qwen3.8-Max", subagentsNo}}
		opts, ok, err := runSubscriptionSetup(t, setupTestConfig(t, selector), sub)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.Model != "qmodel_38max" {
			t.Fatalf("model = %q, want the wire id", opts.Model)
		}
		if got := sub.provisioned[0][0].Model; got != "qmodel_38max" {
			t.Fatalf("provisioned %q, want the wire id", got)
		}
	})

	t.Run("a login row written with a display path is still the same row", func(t *testing.T) {
		sub := openCodeLike()
		sub.check = turn.SignInCheck{State: turn.SignInUsable}
		// A real listing names no path; the row a legacy configuration wrote
		// carries the one it displayed.
		legacy := sub.offers[0]
		legacy.APIPath = "/chat/completions"
		cfg := setupTestConfig(t, &fakeSelector{selects: []string{"glm-5.3", "high", subagentsNo}})
		legacyID := offerRowSeed(t, cfg, sub, legacy, "sk-legacy-row")
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: legacy.Provider, Model: legacy.Model, BaseURL: legacy.BaseURL, APIPath: legacy.APIPath,
			CapEfforts: &[]string{"low", "high"},
		})
		// The target row is found through the same rule the save uses.
		setup := newLLMSetup(cfg)
		setup.setChoice(subscriptionChoice(sub))
		setup.offers = sub.offers
		setup.selectedOfferIdx = 0
		if row, found, err := setup.storedRow(); err != nil || !found || row.ID != legacyID {
			t.Fatalf("found=%t err=%v, want the legacy row recognised", found, err)
		}
		setup.closeState()
		opts, ok, err := runSubscriptionSetup(t, cfg, sub)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		rep, err := process.Execute(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}, opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.ID != legacyID || row.APIPath != "/chat/completions" {
			t.Fatalf("row = %+v, want the legacy row updated in place", row)
		}
		if row.CapDefaultEffort != "high" {
			t.Fatalf("cap_default_effort = %q, want the level saved on that row", row.CapDefaultEffort)
		}
	})
}

// The Off switch is a capability, not a level: the custom form's tick writes
// cap_reasoning_off and never cap_efforts, withdrawing it removes Off from the
// page while a stale "none" default falls back, and a source that says the model
// cannot turn thinking off wins over a weaker one that says it can.
func TestConnectDefaultEffortOffSplit(t *testing.T) {
	installEffortTestCatalog(t)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}

	t.Run("a custom model's off tick is a column, never a level", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{
			confirms: []bool{false},
			// none, low and medium: none first, then the ticks.
			multiSelects: [][]int{{0, 2, 3}},
			selects:      []string{"none"},
		})
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapReasoningOff == nil || !*row.CapReasoningOff {
			t.Fatalf("cap_reasoning_off = %v, want true", row.CapReasoningOff)
		}
		if !reflect.DeepEqual(row.CapEfforts, []string{"low", "medium"}) {
			t.Fatalf("cap_efforts = %#v, want the levels without none", row.CapEfforts)
		}
		if row.CapDefaultEffort != "none" {
			t.Fatalf("cap_default_effort = %q, want none", row.CapDefaultEffort)
		}
	})

	t.Run("withdrawing the Off declaration removes it and the stale none falls back", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{
			// Declining the connection test, then confirming the save over the
			// row this install already holds.
			confirms:     []bool{false, true},
			multiSelects: [][]int{{2, 4}},
		})
		// The row declared Off and a none default last time; this pass ticks low
		// and high and leaves Off unticked.
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "custom", Model: "gpt-4o-vendor", BaseURL: "https://api.example.com/v1",
			APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-vendor"),
			CapEfforts: &[]string{"low", "medium"}, CapReasoningOff: boolPtrTUI(true),
			CapDefaultEffort: strPtrTUI("none"),
		})
		selector := cfg.Selector.(*fakeSelector)
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		// The capability page opened on the stored declaration; the save withdrew
		// it, so the level page has no Off and the stale none is not offered.
		if got := selector.multiDefaults[0]; !reflect.DeepEqual(got, []int{0, 2, 3}) {
			t.Fatalf("capability page opened on %v, want the row's declaration replayed", got)
		}
		var effortOptions []string
		for i, label := range selector.selectLabels {
			if strings.HasPrefix(label, "Default reasoning effort") {
				effortOptions = selector.selectOptions[i]
			}
		}
		if !reflect.DeepEqual(effortOptions, []string{"low", "high"}) {
			t.Fatalf("effort page = %#v, want the levels just declared and no off switch", effortOptions)
		}
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "high" {
			t.Fatalf("cap default = %v, want the level nearest to medium", opts.CapDefaultEffort)
		}
	})

	t.Run("a catalog-known model keeps the catalog's none, not the row's legacy no", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "off-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-live"), CapReasoningOff: boolPtrTUI(false),
		})
		setup := apiKeyEffortSetup(cfg, "openai", "off-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
			t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
		}
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"none", "low", "medium"}) {
			t.Fatalf("effort page = %#v, want the catalog's own none; the row's legacy no is not read", got)
		}
	})

	t.Run("a login-backed row keeps its own no over the catalog's none", func(t *testing.T) {
		registerQoderCNLoginBacked(t)
		cfg := setupTestConfig(t, &fakeSelector{})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "qodercn", Model: "off-model", BaseURL: "https://gateway.qoder.com.cn",
			APIKey: strPtrTUI("sk-live"), CapReasoningOff: boolPtrTUI(false),
		})
		setup := apiKeyEffortSetup(cfg, "qodercn", "off-model", "https://gateway.qoder.com.cn")
		defer setup.closeState()
		if ok, err := setup.promptDefaultEffort(); err != nil || !ok {
			t.Fatalf("promptDefaultEffort ok=%t err=%v", ok, err)
		}
		if got := cfg.Selector.(*fakeSelector).selectOptions[0]; !reflect.DeepEqual(got, []string{"low", "medium"}) {
			t.Fatalf("effort page = %#v, want the login-backed row's own no to hide the off switch", got)
		}
	})

	t.Run("a subscription never touches the listing's off switch", func(t *testing.T) {
		sub := chatGPTLike()
		sub.offers = []subscription.Offer{{
			Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-offered",
			BaseURL: openai.CodexBaseURL, APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
			Efforts: []string{"none", "low", "medium"},
		}}
		selector := &fakeSelector{confirms: []bool{true}, selects: []string{"gpt-offered", "none", subagentsNo}}
		cfg := setupTestConfig(t, selector)
		opts, ok, err := runSubscriptionSetup(t, cfg, sub)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.CapReasoningOff != nil {
			t.Fatalf("options carry reasoning off = %v, want the listing to own it", *opts.CapReasoningOff)
		}
		if opts.CapDefaultEffort == nil || *opts.CapDefaultEffort != "none" {
			t.Fatalf("cap default = %v, want none", opts.CapDefaultEffort)
		}
		// The offer travels unmodified: the wizard never rewrites its switch.
		if sub.provisioned[0][0].ReasoningOff != nil {
			t.Fatalf("offer reasoning off = %v, want the listing's own value", *sub.provisioned[0][0].ReasoningOff)
		}
	})
}

// The connection test carries the level this flow chose — it is the one request
// that would catch a level the model refuses — and that level is still stored as
// the row's own default, never as the params the probe sent. The session /connect
// switches then receives the answer explicitly, so a level that was cleared stays
// cleared (plan 311).
func TestConnectDefaultEffortProbeAndSession(t *testing.T) {
	installEffortTestCatalog(t)

	t.Run("the probe sends the chosen level and the save stores it as a default", func(t *testing.T) {
		probes := stubLLMProbeInput(t)
		cfg := setupTestConfig(t, &fakeSelector{
			confirms:     []bool{false, true},
			multiSelects: [][]int{{2, 4}},
			selects:      []string{"high"},
		})
		// The row already carries request parameters and a level of its own.
		params := `{"temperature":0.2,"reasoning":{"effort":"low"}}`
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "custom", Model: "gpt-4o-vendor", BaseURL: "https://api.example.com/v1",
			APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-vendor"),
			ParamsJSON: &params, CapEfforts: &[]string{"low", "high"},
		})
		opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		// The connection test is asked last, and it is the only "no" here.
		selector := cfg.Selector.(*fakeSelector)
		if len(selector.confirmLabels) < 1 || !strings.Contains(selector.confirmLabels[0], "Test connection?") {
			t.Fatalf("confirmations = %#v, want the connection test first", selector.confirmLabels)
		}
		if len(*probes) != 0 {
			t.Fatalf("probes = %d, want the test declined", len(*probes))
		}
		// The same flow with the test accepted sends one request carrying the
		// level chosen on the page.
		cfg = setupTestConfig(t, &fakeSelector{
			confirms:     []bool{true, true},
			multiSelects: [][]int{{2, 4}},
			selects:      []string{"high"},
		})
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "custom", Model: "gpt-4o-vendor", BaseURL: "https://api.example.com/v1",
			APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-vendor"),
			ParamsJSON: &params, CapEfforts: &[]string{"low", "high"},
		})
		opts, ok, err = PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "gpt-4o-vendor",
		}))
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if len(*probes) != 1 {
			t.Fatalf("probes = %d, want one request", len(*probes))
		}
		sent := (*probes)[0].ParamsJSON
		if sent == nil || !strings.Contains(*sent, `"effort":"high"`) {
			t.Fatalf("probe params = %v, want the level chosen on the page", sent)
		}
		if !strings.Contains(*sent, `"temperature":0.2`) || strings.Contains(*sent, `"low"`) {
			t.Fatalf("probe params = %q, want the row's other fields and no stale level", *sent)
		}
		// Nothing of the probe is what gets stored: the level is the row's
		// default and the params keep their other fields only.
		rep, err := process.Execute(process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}, opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapDefaultEffort != "high" {
			t.Fatalf("cap_default_effort = %q, want high", row.CapDefaultEffort)
		}
		if strings.Contains(row.ParamsJSON, `"effort"`) || !strings.Contains(row.ParamsJSON, `"temperature":0.2`) {
			t.Fatalf("params = %q, want the effort cleared and the rest kept", row.ParamsJSON)
		}
	})

	t.Run("the session is switched with the answer this flow gave", func(t *testing.T) {
		// The row this flow updates already carries a level the user is about to
		// replace: the session must take the new one, not the stored one.
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte("agents: {}\n"), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		t.Setenv("FOREBRAIN_HOME", home)
		process.ResetResolve()
		t.Cleanup(process.ResetResolve)
		cfg := PromptConfig{Home: home, ConfigPath: filepath.Join(home, "forebrain.yaml")}
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "levels-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-live"), CapDefaultEffort: strPtrTUI("low"),
		})

		for _, tc := range []struct {
			name  string
			label string
			want  string
		}{
			{name: "a level", label: "high", want: "high"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				selector := &fakeSelector{
					selects:  []string{"OpenAI", "levels-model", tc.label, subagentsNo},
					inputs:   []string{"sk-live"},
					confirms: []bool{false, true}, // no connection test; replace the stored key
				}
				session := &recordingSession{}
				var out bytes.Buffer
				c := &commandController{session: session, renderer: NewRenderer(&out, &out), selector: selector, home: home}
				ask := func(prompt PromptConfig) (process.Options, bool, error) {
					prompt.Selector = selector
					prompt.Output = io.Discard
					return PromptMainLLMSetup(prompt)
				}
				if !c.runConnect(context.Background(), "session-1", ask) {
					t.Fatalf("runConnect printed an error: %q", out.String())
				}
				if session.synced != 1 {
					t.Fatalf("SyncConfig calls = %d, want the config adopted before the model", session.synced)
				}
				if session.effort == nil {
					t.Fatal("SelectModel was given no effort: the flow's answer would be lost")
				}
				if *session.effort != tc.want {
					t.Fatalf("session effort = %q, want %q", *session.effort, tc.want)
				}
				if session.choice.Model != "levels-model" {
					t.Fatalf("session choice = %+v", session.choice)
				}
				if session.choice.ID == "" {
					t.Fatal("the session was not given the row the save wrote")
				}
				// The row the session was pointed at carries the same answer.
				row := readRow(t, cfg, session.choice.ID)
				if row.CapDefaultEffort != tc.want {
					t.Fatalf("cap_default_effort = %q, want %q", row.CapDefaultEffort, tc.want)
				}
			})
		}
	})
}

// The connect completion card names the model the way every other surface
// does: the installed listing's display name, never the raw wire id.
func TestConnectMessageShowsTheReadableModelName(t *testing.T) {
	installEffortTestCatalog(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte("agents: {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("FOREBRAIN_HOME", home)
	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
	llm.SetBuiltinModels("openai", []llm.Model{{ID: "levels-model", Name: "Levels Model"}})
	t.Cleanup(func() { llm.SetBuiltinModels("openai", nil) })

	session := &recordingSession{}
	setForcedTermSize(100, 30)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	c := &commandController{session: session, renderer: r, selector: &fakeSelector{}, home: home}
	ask := func(PromptConfig) (process.Options, bool, error) {
		return process.Options{
			Provider: "openai", Model: "levels-model",
			BaseURL: "https://api.openai.com/v1", APIKey: "sk-live",
		}, true, nil
	}
	if !c.runConnect(context.Background(), "session-1", ask) {
		t.Fatalf("runConnect printed an error: %q", out.String())
	}
	text := paintedScreen(r)
	if !strings.Contains(text, "Provider configured: openai/Levels Model") {
		t.Fatalf("connect message = %q, want the readable model label", text)
	}
	if strings.Contains(text, "levels-model") {
		t.Fatalf("connect message = %q, must not name the raw wire id", text)
	}
}

// recordingSession is the slice of the session surface /connect drives: the
// configuration adoption, the model switch, and the footer reads. Any other
// method is a bug in this test.
type recordingSession struct {
	Session
	synced int
	choice turn.ModelChoice
	effort *string
}

func (s *recordingSession) SyncConfig(context.Context) error {
	s.synced++
	return nil
}

func (s *recordingSession) SelectModel(_ context.Context, _ string, choice turn.ModelChoice, effort *string) error {
	s.choice, s.effort = choice, effort
	return nil
}

func (s *recordingSession) CurrentModelOption() string                 { return "openai/levels-model" }
func (s *recordingSession) CurrentModelRowID() string                  { return "" }
func (s *recordingSession) ModelSummaryString() string                 { return "openai/levels-model" }
func (s *recordingSession) CurrentModelReasoningEffort() string        { return "" }
func (s *recordingSession) SurfaceContextOccupancy(string) (int, bool) { return 0, false }
func (s *recordingSession) SurfaceComposerTokenStats(string, int) ComposerTokenStats {
	return ComposerTokenStats{}
}

// The model page and the default-effort page as a real terminal draws them and
// reads them (plan 311): the model list is one choice among tabs, with no
// checkbox glyph and no space-to-toggle hint, and the level page states the model
// it configures in the page itself. Enter confirms the row the page opened on and
// Esc walks back — the keys, not the fake selector's answers.
func TestConnectDefaultEffortRendersSingleChoice(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	// One model per plan, so the picker draws a tab bar and the choice is a row
	// among them rather than a name that could be confused with the endpoint.
	sub.offers = []subscription.Offer{
		{Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-future", BaseURL: openai.CodexBaseURL,
			APIPath: "/responses", PlanLabel: "ChatGPT plan", Default: true,
			Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
		{Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-second", BaseURL: openai.CodexBaseURL,
			APIPath: "/responses", PlanLabel: "ChatGPT team", Efforts: []string{"low", "high"}},
	}
	panel := newConnectPanel(t, 100, 30)
	cfg := setupTestConfig(t, panel)
	answer := startConnectSetup(t, cfg, sub)

	models := waitForPanelText(panel.render, "Choose the model to add")
	for _, want := range []string{"ChatGPT", "ChatGPT plan 1", "ChatGPT team 1", "gpt-future", "enter to confirm", "esc to go back"} {
		if !strings.Contains(models, want) {
			t.Fatalf("model page = %q, want it to carry %q", models, want)
		}
	}
	// Tab reaches the other plan's row: the tabs are the plans, and each one's
	// model is its own row.
	panel.typeKeys(t, "\t")
	if other := waitForPanelText(panel.render, "gpt-second"); !strings.Contains(other, "gpt-second") {
		t.Fatalf("other tab = %q, want the second plan's model", other)
	}
	panel.typeKeys(t, "\t")
	waitForPanelText(panel.render, "gpt-future")
	if strings.Contains(models, "space to select") {
		t.Fatalf("model page = %q, one model is chosen, not ticked", models)
	}
	if strings.ContainsAny(models, selectorCheckedGlyph+selectorUncheckedGlyph) {
		t.Fatalf("model page = %q, want no check-box glyph on a single choice", models)
	}

	// Enter takes the row the page opened on — the plan's default — to the level
	// page.
	panel.typeKeys(t, "\r")
	effort := waitForPanelText(panel.render, "Default reasoning effort")
	for _, want := range []string{
		"Choose the default for chatgpt/gpt-future.",
		"low", "medium", "high",
		"enter to confirm", "esc to go back",
	} {
		if !strings.Contains(effort, want) {
			t.Fatalf("effort page = %q, want it to carry %q", effort, want)
		}
	}
	if strings.Contains(effort, "none") {
		t.Fatalf("effort page = %q, this model cannot turn thinking off", effort)
	}
	// The rows are the wire ids themselves (owner 2026-12-02), and no row stands
	// for the provider deciding any more: the list is the model's levels alone.
	if strings.Contains(effort, "xhigh") {
		t.Fatalf("effort page = %q, want only the levels the model offers", effort)
	}

	// Esc goes back to the model list, not out of the flow: the person is one
	// page away from the answer they were giving.
	panel.typeKeys(t, "\x1b")
	back := waitForPanelText(panel.render, "Choose the model to add")
	if !strings.Contains(back, "gpt-future") {
		t.Fatalf("page after Esc = %q, want the model list", back)
	}

	got := panel.finish(t, answer)
	if got.ok || got.opts.Provider != "" {
		t.Fatalf("answer = %+v ok=%t, Esc writes nothing", got.opts, got.ok)
	}
	if len(sub.provisioned) != 0 {
		t.Fatalf("provisioned %+v, Esc writes nothing", sub.provisioned)
	}
}

// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model an entry names, with the row ids llm-1,
// llm-2, … in order. A definition names one of them with default_model.
// modelRowsForTest is how a fixture seeds the install's model table (plan 315):
// one fb_llm_models row per model an entry names — `model: [a, b]` expanding
// the way a provider list used to — with the row ids llm-1, llm-2, … in order.
// A definition names one of them with default_model; a built-in subagent type
// names one in agents.subagent_models.<type>.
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

// The built-in model page offers what the provider itself lists for this key
// (plan 434): the picker's ids are the answer's, in its order, and the request
// that fetched them names the endpoint the flow chose — including an
// Anthropic-compatible one, whose protocol comes from the registry row rather
// than from the provider's default.
func TestSetupPickModelListsTheProvidersModels(t *testing.T) {
	calls := stubProviderModels(t, []string{"glm-5.3", "glm-5.3-flash"}, nil)
	selector := &fakeSelector{
		// Z.AI offers six endpoints, so the provider page is followed by the
		// endpoint page; this one is Messages-compatible. Pages after the model
		// (effort, context window, max output, subagents) take their defaults.
		selects:  []string{"Z.AI", "China — https://open.bigmodel.cn/api/anthropic/v1/messages", "glm-5.3-flash"},
		inputs:   []string{"sk-zhipu"},
		confirms: []bool{false}, // no connection test
	}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if opts.Model != "glm-5.3-flash" {
		t.Fatalf("model = %q, want the picker's second id", opts.Model)
	}
	// The flow saves the endpoint the plan's pages chose; the row's api_path is
	// still the empty "the provider decides" this flow has always written, which
	// the write path normalizes (unchanged by plan 434 — the picker only reads).
	if opts.Provider != "zhipuai" || opts.BaseURL != "https://open.bigmodel.cn/api/anthropic" {
		t.Fatalf("saved row = %s/%s, want the chosen Anthropic endpoint", opts.Provider, opts.BaseURL)
	}
	if len(*calls) != 1 {
		t.Fatalf("list calls = %d, want exactly one", len(*calls))
	}
	asked := (*calls)[0]
	if asked.Provider != "zhipuai" || asked.BaseURL != "https://open.bigmodel.cn/api/anthropic" {
		t.Fatalf("list asked %+v, want the chosen provider and endpoint", asked)
	}
	if asked.APIPath != appcfg.APIPathAnthropicMessages {
		t.Fatalf("list api path = %q, want the endpoint's own /v1/messages", asked.APIPath)
	}
	if asked.APIKey == nil || *asked.APIKey != "sk-zhipu" {
		t.Fatalf("list key = %v, want the typed key", asked.APIKey)
	}
	// The page itself offered those ids, and the manual escape hatch after them.
	modelOptions := selector.selectOptions[2]
	if len(modelOptions) != 3 || modelOptions[0] != "glm-5.3" || modelOptions[1] != "glm-5.3-flash" || modelOptions[2] != manualModelInput {
		t.Fatalf("model page options = %#v", modelOptions)
	}
}

// A provider that answers nothing leaves the page exactly as it was before the
// picker existed — one «Model ID» input — and says nothing about the failure.
func TestSetupPickModelFallsBackToTypingWhenTheProviderListsNothing(t *testing.T) {
	calls := stubProviderModels(t, nil, errors.New("the API key was refused"))
	var out bytes.Buffer
	cfg := setupTestConfig(t, &fakeSelector{
		selects:  []string{"OpenAI", subagentsNo},
		inputs:   []string{"sk-live", "gpt-5.5"},
		confirms: []bool{false}, // no connection test
	})
	cfg.Output = &out
	opts, ok, err := PromptMainLLMSetup(cfg)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if len(*calls) != 1 {
		t.Fatalf("list calls = %d, want the one that was refused", len(*calls))
	}
	if opts.Model != "gpt-5.5" {
		t.Fatalf("model = %q, want the typed id", opts.Model)
	}
	selector := cfg.Selector.(*fakeSelector)
	for _, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Model\n") {
			t.Fatalf("the model page was a picker although the provider listed nothing: %#v", selector.selectLabels)
		}
	}
	typed := false
	for _, label := range selector.inputLabels {
		if strings.HasPrefix(label, "Model ID") {
			typed = true
		}
	}
	if !typed {
		t.Fatalf("input pages = %#v, want the plain Model ID page", selector.inputLabels)
	}
	if strings.Contains(out.String(), "refused") {
		t.Fatalf("output = %q, want nothing printed about the refusal", out.String())
	}
}

// 「自定义」 is typed, never listed (owner 2026-12-02): the provider has no API to
// ask, so nothing is asked.
func TestSetupPickModelNeverAsksACustomProvider(t *testing.T) {
	calls := stubProviderModels(t, []string{"should-not-appear"}, nil)
	cfg := setupTestConfig(t, &fakeSelector{confirms: []bool{false}, multiSelects: [][]int{{}}})
	opts, ok, err := PromptMainLLMSetup(withCustomAnswers(cfg, customAnswers{
		baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
		key: "sk-vendor", model: "gpt-4o-vendor",
	}))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if len(*calls) != 0 {
		t.Fatalf("list calls = %d, want none for a custom model", len(*calls))
	}
	if opts.Model != "gpt-4o-vendor" {
		t.Fatalf("model = %q", opts.Model)
	}
}

// Without a key there is nothing to ask, and the page is the plain input: the
// same rule the web form applies (both a provider and a key).
func TestSetupPickModelDoesNotAskWithoutAKey(t *testing.T) {
	calls := stubProviderModels(t, []string{"gpt-5.5"}, nil)
	selector := &fakeSelector{inputs: []string{"gpt-5.5"}}
	setup := newLLMSetup(setupTestConfig(t, selector))
	setup.setChoice(providerChoice{
		Group: "OpenAI", Label: "OpenAI API key", Provider: "openai",
		DefaultBaseURL: "https://api.openai.com/v1", SupportsAPIPath: true,
	})
	setup.page = setupPageModel
	ok, err := setup.pickModel()
	if err != nil || !ok {
		t.Fatalf("pickModel err=%v ok=%t", err, ok)
	}
	if len(*calls) != 0 {
		t.Fatalf("list calls = %d, want none without a key", len(*calls))
	}
	if setup.model != "gpt-5.5" {
		t.Fatalf("model = %q, want the typed id", setup.model)
	}
	for _, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Model\n") {
			t.Fatalf("the model page was a picker without a key: %#v", selector.selectLabels)
		}
	}
}

// Every model configured with a typed key — a built-in provider's or a custom
// one — states the inputs it accepts and may send one request before the review,
// in that order and after the default thinking level. A sign-in's row comes
// from its listing, so its flow asks neither.
func TestKeyedFlowsAskTheInputsThenTheConnectionTest(t *testing.T) {
	installEffortTestCatalog(t)

	keyed := apiKeyEffortSetup(setupTestConfig(t, &fakeSelector{}), "openai", "levels-model", "https://api.openai.com/v1")
	defer keyed.closeState()
	if got, want := keyed.flowPages(), []int{
		setupPageProvider, setupPageCredentials, setupPageModel, setupPageEffort,
		setupPageContextWindow, setupPageMaxOutput,
		setupPageInputs, setupPageConnection, setupPageSubagents, setupPageReview,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("api-key flow = %v, want %v", got, want)
	}

	custom := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
	custom.setChoice(customChoice())
	custom.model, custom.baseURL, custom.apiPath = "messages-model", "https://api.example.com/v1", appcfg.APIPathChatCompletions
	defer custom.closeState()
	if got, want := custom.flowPages(), []int{
		setupPageProvider, setupPageBaseURL, setupPageProtocol, setupPageCredentials, setupPageCustomModel, setupPageCatalogProvider,
		setupPageEffort, setupPageContextWindow, setupPageMaxOutput,
		setupPageInputs, setupPageConnection, setupPageSubagents, setupPageReview,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("custom flow = %v, want %v", got, want)
	}

	offer := subscription.Offer{Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-offered", BaseURL: "https://chatgpt.example.com"}
	sub := subscriptionEffortSetup(t, setupTestConfig(t, &fakeSelector{}), offer)
	defer sub.closeState()
	pages := sub.flowPages()
	if slices.Contains(pages, setupPageInputs) || slices.Contains(pages, setupPageConnection) {
		t.Fatalf("sign-in flow = %v, want neither the inputs page nor the connection test", pages)
	}
	if slices.Contains(pages, setupPageContextWindow) || slices.Contains(pages, setupPageMaxOutput) {
		t.Fatalf("sign-in flow = %v, want neither token-limit page", pages)
	}
}

// Walking the api-key flow end to end: the pages come in that order, the test
// sends one request to the provider the key was typed for, and the ticked
// inputs are what the review lists and the options carry.
func TestAPIKeyFlowAsksTheInputsBeforeTheConnectionTest(t *testing.T) {
	installEffortTestCatalog(t)
	probes := stubLLMProbeInput(t)
	selector := &backtrackSelector{fakeSelector: fakeSelector{
		selects:      []string{"OpenAI", "levels-model", "high", subagentsNo},
		inputs:       []string{"sk-live"},
		confirms:     []bool{true},
		multiSelects: [][]int{{0, 1}}, // images and PDF
	}}
	opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	want := "Connect a model → OpenAI API key → Model → Default reasoning effort → Context window → Max output → Supported inputs → Test connection? → Subagents → Review"
	if got := strings.Join(selector.pages, " → "); got != want {
		t.Fatalf("pages = %s, want %s", got, want)
	}
	if got := selector.multiOptions[0]; !reflect.DeepEqual(got, []string{"Images", "PDF", "Video", "Audio"}) {
		t.Fatalf("inputs page = %#v, want the four kinds as one multi-select", got)
	}
	if len(*probes) != 1 {
		t.Fatalf("probes = %d, want the one test request", len(*probes))
	}
	in := (*probes)[0]
	if in.Provider != "openai" || in.Model != "levels-model" || in.BaseURL != "https://api.openai.com/v1" ||
		in.APIKey == nil || *in.APIKey != "sk-live" {
		t.Fatalf("probe input = %+v, want the row this save writes", in)
	}
	if opts.CapImages == nil || !*opts.CapImages || opts.CapPDF == nil || !*opts.CapPDF ||
		opts.CapVideo == nil || *opts.CapVideo || opts.CapAudio == nil || *opts.CapAudio {
		t.Fatalf("options = %+v, want images and PDF only", opts)
	}
}

// A failed test on the api-key flow reports it, saves nothing, and goes back a
// page — the supported-inputs page — where the answers can be changed.
func TestAPIKeyTestConnectionFailureSavesNothing(t *testing.T) {
	installEffortTestCatalog(t)
	stubLLMProbe(t, errors.New("the API key was refused"))
	out := &bytes.Buffer{}
	selector := &backtrackSelector{fakeSelector: fakeSelector{
		selects:  []string{"OpenAI", "levels-model", "high", subagentsNo},
		inputs:   []string{"sk-wrong"},
		confirms: []bool{true, false}, // test once, then skip it
	}}
	cfg := setupTestConfig(t, selector)
	cfg.Output = out
	if _, ok, err := PromptMainLLMSetup(cfg); err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	for _, want := range []string{"Connection failed", "the API key was refused", "Nothing was saved."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report = %q, want it to carry %q", out.String(), want)
		}
	}
	if got := strings.Count(strings.Join(selector.pages, " → "), "Supported inputs"); got != 2 {
		t.Fatalf("pages = %s, want the inputs page asked again after the failure", strings.Join(selector.pages, " → "))
	}
}

// The page opens on what the model data says the model accepts: the models.json
// this build ships and the one in the forebrain home.
func TestInputsPageOpensOnTheModelData(t *testing.T) {
	dir := t.TempDir()
	shipped, home := filepath.Join(dir, "models.json"), filepath.Join(dir, "home", "models.json")
	if err := os.MkdirAll(filepath.Dir(home), 0o755); err != nil {
		t.Fatalf("home dir: %v", err)
	}
	if err := os.WriteFile(shipped, []byte(`{"openai/shipped-model": {"id":"openai/shipped-model",
		"attachment": true, "modalities": {"input": ["text", "pdf"]}}}`), 0o600); err != nil {
		t.Fatalf("write shipped: %v", err)
	}
	if err := os.WriteFile(home, []byte(`{"openai/home-model": {"id":"openai/home-model",
		"attachment": false, "modalities": {"input": ["text", "video", "audio"]}}}`), 0o600); err != nil {
		t.Fatalf("write home: %v", err)
	}
	cat, err := llm.LoadWithSupplement(shipped, home)
	if err != nil {
		t.Fatalf("load model data: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if embedded, err := llm.Parse(data); err == nil {
			t.Cleanup(func() { llm.SetGlobalCatalogForTest(embedded) })
		}
	}

	for _, tc := range []struct {
		name  string
		model string
		want  []int
	}{
		// attachment says nothing about images any more: the input modality
		// does, and [text, pdf] holds none (owner 2026-12-05).
		{"the shipped file", "shipped-model", []int{1}},
		{"the home file", "home-model", []int{2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := setupTestConfig(t, &fakeSelector{})
			setup := apiKeyEffortSetup(cfg, "openai", tc.model, "https://api.openai.com/v1")
			defer setup.closeState()
			if ok, err := setup.pickInputs(); err != nil || !ok {
				t.Fatalf("pickInputs ok=%t err=%v", ok, err)
			}
			selector := cfg.Selector.(*fakeSelector)
			if got := selector.multiDefaults[0]; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("page opened on %v, want %v", got, tc.want)
			}
			if !reflect.DeepEqual(setup.inputs, inputKindsFor(tc.want)) {
				t.Fatalf("answer = %v, want the kinds the page opened on", setup.inputs)
			}
		})
	}

	// A custom model reads the same data through the provider its page named.
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := newLLMSetup(cfg)
	setup.setChoice(customChoice())
	setup.model, setup.baseURL, setup.apiPath = "home-model", "https://api.example.com/v1", appcfg.APIPathChatCompletions
	setup.catalogProvider = "openai"
	defer setup.closeState()
	if ok, err := setup.pickInputs(); err != nil || !ok {
		t.Fatalf("pickInputs ok=%t err=%v", ok, err)
	}
	if got := cfg.Selector.(*fakeSelector).multiDefaults[0]; !reflect.DeepEqual(got, []int{2, 3}) {
		t.Fatalf("custom page opened on %v, want the home file's video and audio", got)
	}
}

// inputKindsFor is the kind ids the page's row indices stand for.
func inputKindsFor(idxs []int) []string {
	kinds := make([]string, 0, len(idxs))
	for _, idx := range idxs {
		kinds = append(kinds, inputKinds[idx].ID)
	}
	return kinds
}

// A model neither file describes opens on what the row being replaced already
// states, so re-connecting it does not silently drop those inputs.
func TestInputsPageOpensOnTheStoredRowForAModelNothingDescribes(t *testing.T) {
	installEffortTestCatalog(t)
	cfg := setupTestConfig(t, &fakeSelector{})
	seedEffortRow(t, cfg, process.LLMModelInput{
		Provider: "openai", Model: "unlisted-model", BaseURL: "https://api.openai.com/v1",
		APIKey: strPtrTUI("sk-old"), CapPDF: boolPtrTUI(true),
	})
	setup := apiKeyEffortSetup(cfg, "openai", "unlisted-model", "https://api.openai.com/v1")
	defer setup.closeState()
	if ok, err := setup.pickInputs(); err != nil || !ok {
		t.Fatalf("pickInputs ok=%t err=%v", ok, err)
	}
	if got := cfg.Selector.(*fakeSelector).multiDefaults[0]; !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("page opened on %v, want the row's PDF", got)
	}
}

// The page's answer is the row's own: the save writes all four columns, on a
// new row and over the one it replaces.
func TestInputsAnswerIsSavedOnTheRow(t *testing.T) {
	installEffortTestCatalog(t)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}

	cfg := setupTestConfig(t, &fakeSelector{
		selects:      []string{"OpenAI", "levels-model", "high", subagentsNo},
		inputs:       []string{"sk-live"},
		confirms:     []bool{false},
		multiSelects: [][]int{{1, 3}}, // PDF and audio
	})
	opts, ok, err := PromptMainLLMSetup(cfg)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	if !containsFact(cfg.Selector.(*fakeSelector).reviewFacts[0], "Supported inputs", "PDF, Audio") {
		t.Fatalf("review facts = %#v, want the Supported inputs line", cfg.Selector.(*fakeSelector).reviewFacts)
	}
	rep, err := process.Execute(rt(cfg), opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	row := readRow(t, cfg, rep.ModelID)
	if row.CapImages == nil || *row.CapImages || row.CapPDF == nil || !*row.CapPDF ||
		row.CapVideo == nil || *row.CapVideo || row.CapAudio == nil || !*row.CapAudio {
		t.Fatalf("row caps = images %v pdf %v video %v audio %v, want PDF and audio only",
			row.CapImages, row.CapPDF, row.CapVideo, row.CapAudio)
	}

	// Re-configuring the same row replaces all four with the new answer.
	seeded := setupTestConfig(t, &fakeSelector{
		selects:      []string{"OpenAI", "levels-model", "high", subagentsNo},
		inputs:       []string{"sk-live"},
		confirms:     []bool{false, true}, // no test; replace the stored key
		multiSelects: [][]int{{0}},        // images only
	})
	seedEffortRow(t, seeded, process.LLMModelInput{
		Provider: "openai", Model: "levels-model", BaseURL: "https://api.openai.com/v1",
		APIKey: strPtrTUI("sk-old"), CapPDF: boolPtrTUI(true), CapAudio: boolPtrTUI(true),
	})
	opts, ok, err = PromptMainLLMSetup(seeded)
	if err != nil || !ok {
		t.Fatalf("configure again err=%v ok=%t", err, ok)
	}
	rep, err = process.Execute(rt(seeded), opts)
	if err != nil {
		t.Fatalf("Execute again: %v", err)
	}
	row = readRow(t, seeded, rep.ModelID)
	if row.CapImages == nil || !*row.CapImages || row.CapPDF == nil || *row.CapPDF ||
		row.CapVideo == nil || *row.CapVideo || row.CapAudio == nil || *row.CapAudio {
		t.Fatalf("row caps = images %v pdf %v video %v audio %v, want images only",
			row.CapImages, row.CapPDF, row.CapVideo, row.CapAudio)
	}
}

// The sign-in picker's facts are the listing's with the home models.json's row
// over them (owner 2026-12-13): the Start Plan's listing says 500k for
// GLM-5.4, the home row says 1M, and the line under the offer shows the window
// that will be in force. An offer the home file does not name keeps the
// listing's facts.
func TestOfferFactsReadTheHomeRowOverTheListing(t *testing.T) {
	dir := t.TempDir()
	shipped, home := filepath.Join(dir, "shipped", "models.json"), filepath.Join(dir, "home", "models.json")
	for path, body := range map[string]string{
		shipped: `{"zhipuai/glm-5.4":{"id":"zhipuai/glm-5.4","limit":{"context":1000000,"output":131072}}}`,
		home: `{"zcode-start-plan-global/GLM-5.4":{"id":"zcode-start-plan-global/GLM-5.4","attachment":true,
			"modalities":{"input":["text","image","pdf"]},"reasoning_options":[{"type":"effort","values":["low","high","max"]}],
			"limit":{"context":1000000,"output":131072}}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	cat, err := llm.LoadWithSupplement(shipped, home)
	if err != nil {
		t.Fatalf("load model data: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() {
		if data, err := llm.RepoModelsJSONForTest(); err == nil {
			if embedded, err := llm.Parse(data); err == nil {
				llm.SetGlobalCatalogForTest(embedded)
			}
		}
	})

	// The offer as the Start Plan login lists it.
	listing := subscription.Offer{
		Provider: "zcode-start-plan-global", Model: "GLM-5.4", CatalogProvider: "zhipuai",
		ContextWindow: 500000, MaxOutputTokens: 128000,
		Modalities: llm.Modalities{llm.ModalityImage: true, llm.ModalityVideo: true},
		Efforts:    []string{"low", "high"},
	}
	facts := offerFacts(listing)
	if want := formatTokensCompact(1000000) + " window"; facts.Window != want || facts.Window == formatTokensCompact(500000)+" window" {
		t.Fatalf("window = %q, want the home row's %q", facts.Window, want)
	}
	if want := "out " + formatTokensCompact(131072); facts.Output != want {
		t.Fatalf("output = %q, want the home row's %q", facts.Output, want)
	}
	if !reflect.DeepEqual(facts.Levels, []string{"low", "high", "max"}) || facts.Off {
		t.Fatalf("levels = %v off=%v, want the home row's [low high max] with no off switch", facts.Levels, facts.Off)
	}
	// The home row's input kinds are the whole answer: the video the listing
	// named is not among them.
	if !reflect.DeepEqual(facts.Inputs, []string{"Images", "PDF"}) {
		t.Fatalf("inputs = %v, want the home row's [Images PDF]", facts.Inputs)
	}

	// Another plan's offer of the same model is not the one the home row names.
	untouched := offerFacts(subscription.Offer{
		Provider: "another-plan", Model: "GLM-5.4", ContextWindow: 500000,
		Modalities: llm.Modalities{llm.ModalityImage: true, llm.ModalityVideo: true},
		Efforts:    []string{"low", "high"},
	})
	if untouched.Window != formatTokensCompact(500000)+" window" || untouched.Output != "" ||
		!reflect.DeepEqual(untouched.Inputs, []string{"Images", "Video"}) || !reflect.DeepEqual(untouched.Levels, []string{"low", "high"}) {
		t.Fatalf("facts = %+v; want the listing's own", untouched)
	}
}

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
			method:  "China — https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
			wantURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
		},
		{
			name:    "coding global",
			method:  "Global — https://coding-intl.dashscope.aliyuncs.com/v1/chat/completions",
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
		selects:  []string{"MiniMax", "Global — https://api.minimax.io/anthropic/v1/messages", "MiniMax-M2.7"},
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
		inputs:   []string{"sk-test"},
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
		inputs:   []string{"sk-test"},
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
			// The picker's second id and the authorization page; the two
			// token-limit pages are Inputs taking "" as the prefill. This model
			// is in no catalog and names no level, so the level page is skipped.
			// The trailing "" keeps wizardSelector's Review on Save.
			selects: []string{"OpenAI", "gpt-5.5-mini", subagentsNo},
			inputs:  []string{"sk-onboard", "", "", ""},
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
			// Key, then "" on each token-limit Input to accept its prefill,
			// plus one trailing "" so wizardSelector's Review saves.
			inputs: []string{
				"sk-live-secret",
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
			// provider, model, the default level, then the authorization (283);
			// the token-limit pages are Inputs accepting their prefill on "".
			// The last "" keeps wizardSelector's Review on Save.
			selects: []string{"Anthropic", "claude-sonnet-4-6", "high", subagentsNo},
			inputs:  []string{"sk-test", "", "", ""},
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
	// lands on the max output page, which is asked again and opens on what was
	// chosen before; Esc on the connection question lands back on the inputs.
	selector := &backtrackSelector{fakeSelector: fakeSelector{
		selects: []string{"OpenAI", "gpt-5.5", "high", subagentsNo},
		// Key Secret, Context Input, first Max output Input (128000), and the
		// Max output Input asked again on the way back (64000).
		inputs:   []string{"sk-live-secret", "", "128000", "64000"},
		confirms: []bool{false, false}, // no connection test, on either pass
	}, backAt: map[string]int{"Supported inputs": 1, "Test connection?": 1}}
	w := &Wizard{rt: process.Context{Home: home, ConfigPath: cfgPath}, out: io.Discard, selector: selector}
	if err := w.run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if got := strings.Join(selector.pages, " → "); got != "Welcome to Forebrain Harness → OpenAI API key → Model → Default reasoning effort → Context window → Max output → Supported inputs → Max output → Supported inputs → Test connection? → Supported inputs → Test connection? → Subagents → Review" {
		t.Fatalf("pages = %s", got)
	}
	// Esc on the inputs lands on the max output Input page, which prefills the
	// exact value answered there before (128000; the second pass picks 64000).
	var maxDefaults []string
	for i, label := range selector.inputLabels {
		if strings.HasPrefix(label, "Max output\n") {
			maxDefaults = append(maxDefaults, selector.inputDefaults[i])
		}
	}
	if len(maxDefaults) != 2 || maxDefaults[1] != "128000" {
		t.Fatalf("max output Input defaults = %v, want the second pass to open on 128000", maxDefaults)
	}
	loaded := composedConfigForTest(t, home)
	// The configured model is one row of the model table (plan 262), and the
	// effort the wizard picked travels in its params.
	entry := appcfg.EffectiveDefaultLLMFor(&loaded, "main")
	if entry == nil {
		t.Fatal("the configured model does not resolve")
	}
	if params := fmt.Sprintf("%s", entry.Params); !strings.Contains(params, `"effort":"high"`) {
		t.Fatalf("params = %s, want the effort chosen on the level page", params)
	}
	// The max output chosen on the second pass is the row's own override
	// (plan 551).
	if entry.MaxOutputTokens != 64000 {
		t.Fatalf("max output tokens = %d, want the 64000 chosen on the second pass", entry.MaxOutputTokens)
	}
}

// Esc on a later page returns one screen back: a single-way provider returns
// to the provider list on its row, while a multi-endpoint group returns to its
// endpoint sub-page with the cursor on the chosen endpoint (owner 2026-12-23).
func TestSetupBackOnProvidersOpensOnTheChoiceMade(t *testing.T) {
	useSetupTestCatalog(t)
	t.Run("single way in", func(t *testing.T) {
		selector := &backtrackSelector{fakeSelector: fakeSelector{selects: []string{"OpenAI", "OpenAI"}, inputs: []string{"sk-test"}, confirms: []bool{false}}, backAt: map[string]int{"OpenAI API key": 1}}
		if _, _, err := PromptMainLLMSetup(setupTestConfig(t, selector)); err != nil {
			t.Fatalf("setup: %v", err)
		}
		if got := selector.selectDefaults[:2]; strings.Join(got, "|") != "|OpenAI" {
			t.Fatalf("pickers opened on %q, want [\"\" \"OpenAI\"]", got)
		}
	})
	t.Run("by plan back from key resumes endpoint page", func(t *testing.T) {
		selector := &backtrackSelector{fakeSelector: fakeSelector{
			selects: []string{
				"Qwen Cloud",
				"Global — https://coding-intl.dashscope.aliyuncs.com/v1/chat/completions",
				// Answered on the sub-page reopened directly after Key Esc — no
				// provider-list SelectRich in between.
				"China — https://coding.dashscope.aliyuncs.com/v1/chat/completions",
				"qwen3.5-plus",
			},
			inputs: []string{"sk-test"}, confirms: []bool{false, false},
		}, backAt: map[string]int{"Qwen API key": 1}}
		opts, ok, err := PromptMainLLMSetup(setupTestConfig(t, selector))
		if err != nil || !ok {
			t.Fatalf("setup ok=%v err=%v", ok, err)
		}
		wantPages := []string{"Connect a model", "Qwen Cloud", "Qwen API key", "Qwen Cloud", "Qwen API key"}
		if len(selector.pages) < len(wantPages) {
			t.Fatalf("pages = %v, want prefix %v", selector.pages, wantPages)
		}
		for i, want := range wantPages {
			if selector.pages[i] != want {
				t.Fatalf("pages = %v, want prefix %v", selector.pages, wantPages)
			}
		}
		if got := selector.selectDefaults[:3]; strings.Join(got, "|") != "||Global" {
			t.Fatalf("select defaults = %q, want [\"\" \"\" \"Global\"]", got)
		}
		if got := optionsRequestURL(opts); got != "https://coding.dashscope.aliyuncs.com/v1/chat/completions" {
			t.Fatalf("saved request URL = %q, want the endpoint picked on the resumed sub-page", got)
		}
	})
}

type navStep struct {
	kind    string // "home" or "sub"
	wantCur string // expected cursor label (home) or URL (sub); "" when no default
	ok      bool
	pick    string // label (home) or URL (sub) chosen when ok
}

type ladderSelector struct {
	*fakeSelector
	steps []navStep
	at    int
	calls []string
}

func (s *ladderSelector) next(kind string, items []SelectItem, defaultIdx int) (int, bool, error) {
	cur := ""
	if defaultIdx >= 0 && defaultIdx < len(items) {
		if kind == "home" {
			cur = items[defaultIdx].Label
		} else {
			cur = items[defaultIdx].Description
		}
	}
	s.calls = append(s.calls, kind+":"+cur)
	if s.at >= len(s.steps) {
		return -1, false, fmt.Errorf("unexpected extra picker %s", kind)
	}
	st := s.steps[s.at]
	s.at++
	if st.kind != kind || st.wantCur != cur {
		return -1, false, fmt.Errorf("step %d = %s cur %q, want %s cur %q", s.at-1, kind, cur, st.kind, st.wantCur)
	}
	if !st.ok {
		return -1, false, nil
	}
	for i, it := range items {
		key := it.Label
		if kind == "sub" {
			key = it.Description
		}
		if key == st.pick {
			return i, true, nil
		}
	}
	return -1, false, fmt.Errorf("item %q not in %s", st.pick, kind)
}

func (s *ladderSelector) SelectRich(_ string, items []SelectItem, defaultIdx int) (int, bool, error) {
	return s.next("home", items, defaultIdx)
}
func (s *ladderSelector) SelectEndpointPage(_ string, items []SelectItem, defaultIdx int) (int, bool, error) {
	return s.next("sub", items, defaultIdx)
}

func TestPickProviderEscLadderFromBackAndSubPage(t *testing.T) {
	findOpt := func(groupLabel, baseURL string) providerChoice {
		for _, g := range providerGroups {
			if g.Label != groupLabel {
				continue
			}
			for _, o := range g.Options {
				if o.DefaultBaseURL == baseURL {
					return o
				}
			}
		}
		t.Fatalf("missing %s %s", groupLabel, baseURL)
		return providerChoice{}
	}
	const z4URL = "https://open.bigmodel.cn/api/coding/paas/v4/chat/completions"
	z4 := findOpt("Z.AI", "https://open.bigmodel.cn/api/coding/paas/v4")

	t.Run("Key back to sub then Esc to home then Esc closes", func(t *testing.T) {
		sel := &ladderSelector{fakeSelector: &fakeSelector{}, steps: []navStep{
			{kind: "sub", wantCur: z4URL, ok: false},
			{kind: "home", wantCur: "Z.AI", ok: false},
		}}
		s := newLLMSetup(setupTestConfig(t, sel))
		defer s.closeState()
		s.setChoice(z4)
		s.back = true // what run() sets when the Key page answers Esc
		ok, err := s.pickProvider()
		if err != nil || ok {
			t.Fatalf("pickProvider = (%v, %v), want (false, nil)", ok, err)
		}
		if sel.at != 2 {
			t.Fatalf("consumed %d steps, want 2 (pages = %v)", sel.at, sel.calls)
		}
	})

	t.Run("switch endpoint directly on resumed sub-page", func(t *testing.T) {
		sel := &ladderSelector{fakeSelector: &fakeSelector{}, steps: []navStep{
			{kind: "sub", wantCur: z4URL, ok: true, pick: "https://api.z.ai/api/anthropic/v1/messages"},
		}}
		s := newLLMSetup(setupTestConfig(t, sel))
		defer s.closeState()
		s.setChoice(z4)
		s.back = true
		ok, err := s.pickProvider()
		if err != nil || !ok {
			t.Fatalf("pickProvider = (%v, %v), want (true, nil)", ok, err)
		}
		if s.choice.DefaultBaseURL != "https://api.z.ai/api/anthropic" || s.endpointAPIPath() != appcfg.APIPathAnthropicMessages {
			t.Fatalf("switched choice = %s (%s), want Coding Plan Global Anthropic", s.choice.DefaultBaseURL, s.endpointAPIPath())
		}
	})

	t.Run("single endpoint back stays on provider list", func(t *testing.T) {
		openai := findOpt("OpenAI", "https://api.openai.com/v1")
		sel := &ladderSelector{fakeSelector: &fakeSelector{}, steps: []navStep{
			{kind: "home", wantCur: "OpenAI", ok: false},
		}}
		s := newLLMSetup(setupTestConfig(t, sel))
		defer s.closeState()
		s.setChoice(openai)
		s.back = true
		ok, err := s.pickProvider()
		if err != nil || ok || sel.at != 1 {
			t.Fatalf("pickProvider = (%v, %v) at %d, want (false, nil) at 1", ok, err, sel.at)
		}
	})

	t.Run("fresh entry sub Esc unwinds to home on group", func(t *testing.T) {
		sel := &ladderSelector{fakeSelector: &fakeSelector{}, steps: []navStep{
			{kind: "home", wantCur: "", ok: true, pick: "Z.AI"},
			{kind: "sub", wantCur: "", ok: false},
			{kind: "home", wantCur: "Z.AI", ok: false},
		}}
		s := newLLMSetup(setupTestConfig(t, sel))
		defer s.closeState()
		ok, err := s.pickProvider()
		if err != nil || ok || sel.at != 3 {
			t.Fatalf("pickProvider = (%v, %v) at %d, want (false, nil) at 3 (calls %v)", ok, err, sel.at, sel.calls)
		}
	})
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

// ---- Plan 551: TUI /connect token limits (context window and max output) ----

// installTokenLimitCatalog installs the catalog the token-limit tests read and
// restores the embedded one afterwards, the way useSetupTestCatalog does.
func installTokenLimitCatalog(t *testing.T, body string) {
	t.Helper()
	cat, err := llm.Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse token limit catalog: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if embedded, err := llm.Parse(data); err == nil {
			t.Cleanup(func() { llm.SetGlobalCatalogForTest(embedded) })
		}
	}
	stubProviderModelsFromCatalog(t)
}

func int64PtrTUI(value int64) *int64 { return &value }

// parseCapTokenCount is the one parser for non-empty token-limit text:
// positive whole integers with optional case-insensitive K/M suffix, overflow
// checks ahead of the catalog ceiling, and actionable error text.
func TestTUIParseCapTokenCount(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		maximum int64
		want    int64
	}{
		{raw: "131072", maximum: 131072, want: 131072},
		{raw: "128K", maximum: 131072, want: 128000},
		{raw: "128k", maximum: 131072, want: 128000},
		{raw: "1M", maximum: 0, want: 1000000},
		{raw: "1m", maximum: 0, want: 1000000},
		{raw: "  131072  ", maximum: 131072, want: 131072},
		{raw: " 128 K ", maximum: 131072, want: 128000},
		{raw: " 1 m ", maximum: 0, want: 1000000},
		{raw: "9223372036854775807", maximum: 0, want: math.MaxInt64},
	} {
		got, err := parseCapTokenCount(tc.raw, tc.maximum)
		if err != nil || got != tc.want {
			t.Fatalf("parseCapTokenCount(%q, %d) = %d, %v, want %d", tc.raw, tc.maximum, got, err, tc.want)
		}
	}

	for _, raw := range []string{"", " ", "0", "0K", "-1", "-64K", "1.5", "1.5K", "10B", "1G", "K", "1KM", "abc", "1 2K"} {
		if _, err := parseCapTokenCount(raw, 0); err == nil || err.Error() != capTokenSyntaxMessage {
			t.Fatalf("parseCapTokenCount(%q) error = %v, want syntax sentence %q", raw, err, capTokenSyntaxMessage)
		}
	}

	// ParseInt and K/M multiplication overflow fail with the syntax/range
	// sentence even with no catalog ceiling, never with the over-max sentence.
	for _, raw := range []string{"9223372036854775808", "9223372036854776K", "9223372036855M"} {
		if _, err := parseCapTokenCount(raw, 0); err == nil || err.Error() != capTokenSyntaxMessage {
			t.Fatalf("parseCapTokenCount(%q, 0) error = %v, want overflow range sentence", raw, err)
		}
	}

	if _, err := parseCapTokenCount("256K", 131072); err == nil {
		t.Fatal("256K above a 131072 ceiling returned no error")
	} else {
		var over *capAboveMaximumError
		if !errors.As(err, &over) || over.value != 256000 || over.maximum != 131072 {
			t.Fatalf("over-max error = %#v (%v), want value 256000 maximum 131072", over, err)
		}
	}
}

// Default prefill echoes the declared output itself (32000 only when unstated)
// and Context default/Maximum is the declared context (1M when unstated);
// clear value stays min(output, 32000) so entering it clears to the same runtime.
func TestTUICapDefaultBudgetAndMaximum(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		kind                            capKind
		catalog                         tokenLimitCatalog
		wantDefault, wantClear, wantMax int64
	}{
		{"context 128000", capContextWindow, tokenLimitCatalog{ContextWindow: 128000, MaxOutput: 131072}, 128000, 128000, 128000},
		{"context without catalog", capContextWindow, tokenLimitCatalog{}, 1000000, 1000000, 1000000},
		{"output catalog 131072", capMaxOutput, tokenLimitCatalog{MaxOutput: 131072}, 131072, 32000, 131072},
		{"output catalog 8192", capMaxOutput, tokenLimitCatalog{ContextWindow: 128000, MaxOutput: 8192}, 8192, 8192, 8192},
		{"output unknown catalog", capMaxOutput, tokenLimitCatalog{ContextWindow: 128000}, 32000, 32000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := capOfficialValue(tc.kind, tc.catalog); got != tc.wantDefault {
				t.Fatalf("default = %d, want %d", got, tc.wantDefault)
			}
			if got := capClearValue(tc.kind, tc.catalog); got != tc.wantClear {
				t.Fatalf("clear value = %d, want %d", got, tc.wantClear)
			}
			if got := capMaximumFor(tc.kind, tc.catalog); got != tc.wantMax {
				t.Fatalf("maximum = %d, want %d", got, tc.wantMax)
			}
		})
	}
}

// Empty input accepts the input box's current prefill: wizardSelector returns
// the raw empty line verbatim, while fakeSelector and lineSelector substitute
// their default themselves.
func TestTUICapEmptyInputAcceptsPrefill(t *testing.T) {
	installTokenLimitCatalog(t, `{"openai/empty-model": {"id": "openai/empty-model", "limit": {"context": 128000, "output": 131072}}}`)
	seed := func(t *testing.T, cfg PromptConfig) {
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "empty-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapMaxOutput: int64PtrTUI(45678),
		})
	}

	t.Run("raw-preserving wizardSelector gets the prefill after empty", func(t *testing.T) {
		w := &wizardSelector{inputs: []string{""}}
		cfg := setupTestConfig(t, w)
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "openai", "empty-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if len(w.inputDefaults) != 1 || w.inputDefaults[0] != "45678" {
			t.Fatalf("input defaults = %v, want stored prefill 45678", w.inputDefaults)
		}
		if setup.maxOutput.value != 45678 || setup.maxOutput.mode != capModeOverride {
			t.Fatalf("answer = %+v, want the stored 45678 written back", setup.maxOutput)
		}
	})

	t.Run("fakeSelector substitutes its prefill", func(t *testing.T) {
		f := &fakeSelector{inputs: []string{""}}
		cfg := setupTestConfig(t, f)
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "openai", "empty-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.value != 45678 {
			t.Fatalf("value = %d, want the fake prefill 45678", setup.maxOutput.value)
		}
	})

	t.Run("lineSelector substitutes its prefill", func(t *testing.T) {
		ls := &lineSelector{out: io.Discard, readLine: func(context.Context) (string, error) { return "  ", nil }}
		cfg := setupTestConfig(t, ls)
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "openai", "empty-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.value != 45678 {
			t.Fatalf("value = %d, want the line prefill 45678", setup.maxOutput.value)
		}
	})

	t.Run("page accepts prefill text on an empty return", func(t *testing.T) {
		w := &wizardSelector{inputs: []string{""}}
		cfg := setupTestConfig(t, w)
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "openai", "empty-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		// Context has no stored override on this row: prefill is the 128000 default.
		if setup.contextWindow.value != 128000 || setup.contextWindow.mode != capModeClear {
			t.Fatalf("answer = %+v, want the default 128000 clear", setup.contextWindow)
		}
		opts := setup.options()
		if opts.CapContextWindow != nil || !opts.ClearCapContextWindow {
			t.Fatalf("options = %+v, want context clear", opts)
		}
	})
}

// The two token-limit pages are Input pages between Default reasoning effort
// and Supported inputs: exact values prefill with the default and write exact
// overrides or clear on the default number.
func TestTUIKeyedFlowAsksContextWindowThenMaxOutput(t *testing.T) {
	installTokenLimitCatalog(t, `{
		"openai/gpt-5": {"id": "openai/gpt-5", "reasoning": true,
			"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high"]}],
			"limit": {"context": 128000, "output": 32768}}
	}`)
	selector := &fakeSelector{
		selects:  []string{"OpenAI", "gpt-5", "high", subagentsNo},
		inputs:   []string{"sk-live", "64K", "32000"},
		confirms: []bool{false}, // no connection test
	}
	cfg := setupTestConfig(t, selector)
	opts, ok, err := PromptMainLLMSetup(cfg)
	if err != nil || !ok {
		t.Fatalf("configure err=%v ok=%t", err, ok)
	}
	effortIdx, subagentIdx := -1, -1
	for i, label := range selector.selectLabels {
		if strings.HasPrefix(label, "Default reasoning effort") {
			effortIdx = i
		}
		if strings.HasPrefix(label, "Subagents") {
			subagentIdx = i
		}
		if strings.HasPrefix(label, "Context window\n") || strings.HasPrefix(label, "Max output\n") {
			t.Fatalf("token limit page still used Select: %q", label)
		}
	}
	if effortIdx < 0 || subagentIdx != effortIdx+1 {
		t.Fatalf("select pages = %#v, want effort immediately followed by Subagents once caps are Inputs", selector.selectLabels)
	}
	contextIdx, maxIdx := -1, -1
	for i, label := range selector.inputLabels {
		switch {
		case strings.HasPrefix(label, "Context window\n"):
			contextIdx = i
			if !strings.Contains(label, "Set the context window for openai/gpt-5.") ||
				!strings.Contains(label, "Default 128000. Maximum 128000. Enter whole tokens or K/M") {
				t.Fatalf("context title = %q", label)
			}
			if got := selector.inputDefaults[i]; got != "128000" {
				t.Fatalf("context prefill = %q, want 128000", got)
			}
			assertNoCatalogWord(t, label)
		case strings.HasPrefix(label, "Max output\n"):
			maxIdx = i
			if !strings.Contains(label, "Set the per-response token budget for openai/gpt-5.") ||
				!strings.Contains(label, "Default 32768. Maximum 32768. Enter whole tokens or K/M") {
				t.Fatalf("max output title = %q", label)
			}
			if got := selector.inputDefaults[i]; got != "32768" {
				t.Fatalf("max output prefill = %q, want raw declared output 32768", got)
			}
			assertNoCatalogWord(t, label)
		}
	}
	if contextIdx < 0 || maxIdx != contextIdx+1 {
		t.Fatalf("input pages = %#v, want Context window then Max output", selector.inputLabels)
	}
	if len(selector.multiLabels) == 0 || !strings.HasPrefix(selector.multiLabels[0], "Supported inputs") {
		t.Fatalf("multi pages = %#v, want the supported-inputs page", selector.multiLabels)
	}
	if opts.CapContextWindow == nil || *opts.CapContextWindow != 64000 || opts.ClearCapContextWindow {
		t.Fatalf("context window = %v clear=%t, want the 64000 override", opts.CapContextWindow, opts.ClearCapContextWindow)
	}
	if opts.CapMaxOutput != nil || !opts.ClearCapMaxOutput {
		t.Fatalf("max output = %v clear=%t, want the default value cleared", opts.CapMaxOutput, opts.ClearCapMaxOutput)
	}
	facts := selector.reviewFacts[len(selector.reviewFacts)-1]
	if !containsFact(facts, "Context window", "64000") || !containsFact(facts, "Max output", "32000") {
		t.Fatalf("review facts = %+v, want exact Context window 64000 and Max output 32000", facts)
	}
}

// Max output is an exact-token Input page: a value above the catalog maximum
// is re-asked with the reason and the rejected draft, and never written.
func TestTUICapTokenInputRejectsAboveCatalogMaximum(t *testing.T) {
	installTokenLimitCatalog(t, `{
		"zhipuai/glm-5.4": {"id": "zhipuai/glm-5.4", "limit": {"context": 1000000, "output": 131072}}
	}`)
	selector := &fakeSelector{inputs: []string{"256000", "131072"}}
	cfg := setupTestConfig(t, selector)
	setup := apiKeyEffortSetup(cfg, "zhipuai", "glm-5.4", "https://open.bigmodel.cn/api/coding/paas/v4")
	defer setup.closeState()

	if ok, err := setup.promptMaxOutput(); err != nil || !ok {
		t.Fatalf("promptMaxOutput ok=%t err=%v, want the second answer accepted", ok, err)
	}
	var titles []string
	var defaults []string
	for i, label := range selector.inputLabels {
		if strings.HasPrefix(label, "Max output\n") {
			titles = append(titles, label)
			defaults = append(defaults, selector.inputDefaults[i])
		}
	}
	if len(titles) != 2 {
		t.Fatalf("Max output Input calls = %d (titles %v, select labels %v), want a re-ask after 256000", len(titles), titles, selector.selectLabels)
	}
	if !strings.Contains(titles[1], "256000 exceeds the maximum 131072. Enter a smaller value, or 131072 for the default.") {
		t.Fatalf("second Max output title = %q, want the exceeds-maximum reason", titles[1])
	}
	assertNoCatalogWord(t, titles...)
	if defaults[1] != "256000" {
		t.Fatalf("second Max output default = %q, want the rejected draft 256000", defaults[1])
	}
	if !setup.maxOutput.answered || setup.maxOutput.value != 131072 || setup.maxOutput.mode != capModeOverride {
		t.Fatalf("answer = %+v, want the 131072 override", setup.maxOutput)
	}
}

// GLM Max default is 131072: accepting it writes an explicit 131072 override to
// Options, DB and the wire request, while entering 32000 clears to runtime 32000.
func TestTUICapGLMDefaultWritesExplicitOutputAndWire(t *testing.T) {
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}

	t.Run("GLM accept Max default 131072 writes Options DB and wire 131072", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"zhipuai/glm-5.4": {"id": "zhipuai/glm-5.4", "limit": {"context": 1000000, "output": 131072}}}`)
		selector := &fakeSelector{}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "zhipuai", "glm-5.4", "https://open.bigmodel.cn/api/coding/paas/v4")
		setup.apiKey = "sk-local-test"
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if selector.inputDefaults[0] != "1000000" || selector.inputDefaults[1] != "131072" {
			t.Fatalf("prefills = %v, want Context 1000000 and Max 131072", selector.inputDefaults)
		}
		if !strings.Contains(selector.inputLabels[0], "Default 1000000. Maximum 1000000.") ||
			!strings.Contains(selector.inputLabels[1], "Default 131072. Maximum 131072.") {
			t.Fatalf("titles = %v, want Default == Maximum 1000000 and Default == Maximum 131072", selector.inputLabels)
		}
		assertNoCatalogWord(t, selector.inputLabels...)
		if setup.maxOutput.mode != capModeOverride || setup.maxOutput.value != 131072 {
			t.Fatalf("Max answer = %+v, want explicit override 131072", setup.maxOutput)
		}
		opts := setup.options()
		if opts.CapMaxOutput == nil || *opts.CapMaxOutput != 131072 || opts.ClearCapMaxOutput {
			t.Fatalf("Options CapMaxOutput = %v clear=%t, want explicit 131072 override", opts.CapMaxOutput, opts.ClearCapMaxOutput)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapMaxOutput == nil || *row.CapMaxOutput != 131072 {
			t.Fatalf("DB cap_max_output = %v, want explicit 131072", row.CapMaxOutput)
		}
		assertRuntimeTokenLimits(t, row, 1000000, 131072)
		assertWireMaxTokens(t, row, 131072)
		facts := setup.reviewFacts()
		if !containsFact(facts, "Max output", "131072") || !containsFact(facts, "Context window", "1000000") {
			t.Fatalf("review facts = %+v, want 1000000 and 131072", facts)
		}
		for _, f := range facts {
			if f.Label == "Context window" || f.Label == "Max output" {
				assertNoCatalogWord(t, f.Label, f.Value)
			}
		}
	})

	t.Run("GLM typing 32000 clears override and runs and sends 32000", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"zhipuai/glm-5.4": {"id": "zhipuai/glm-5.4", "limit": {"context": 1000000, "output": 131072}}}`)
		selector := &fakeSelector{inputs: []string{"32000"}}
		cfg := setupTestConfig(t, selector)
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "zhipuai", Model: "glm-5.4", BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
			APIKey: strPtrTUI("sk-old"), CapMaxOutput: int64PtrTUI(50000),
		})
		setup := apiKeyEffortSetup(cfg, "zhipuai", "glm-5.4", "https://open.bigmodel.cn/api/coding/paas/v4")
		setup.apiKey = "sk-local-test"
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.mode != capModeClear || setup.maxOutput.value != 32000 {
			t.Fatalf("answer = %+v, want clear at 32000", setup.maxOutput)
		}
		opts := setup.options()
		if opts.CapMaxOutput != nil || !opts.ClearCapMaxOutput {
			t.Fatalf("Options CapMaxOutput = %v clear=%t, want clear", opts.CapMaxOutput, opts.ClearCapMaxOutput)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapMaxOutput != nil {
			t.Fatalf("DB cap_max_output = %v, want nil after clear", *row.CapMaxOutput)
		}
		if got := llm.OutputTokenCap(row.Provider, row.Model, 0); int64(got) != 32000 {
			t.Fatalf("OutputTokenCap after clear = %d, want 32000", got)
		}
		assertWireMaxTokens(t, row, 32000)
	})

	t.Run("output <= 32000 prefills output and clear runs that output", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"openai/small-out": {"id": "openai/small-out", "limit": {"context": 128000, "output": 8192}}}`)
		selector := &fakeSelector{}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "small-out", "https://api.openai.com/v1")
		setup.apiKey = "sk-local-test"
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if selector.inputDefaults[0] != "8192" || !strings.Contains(selector.inputLabels[0], "Default 8192. Maximum 8192.") {
			t.Fatalf("prefill=%q title=%q, want 8192 and Default 8192. Maximum 8192.", selector.inputDefaults[0], selector.inputLabels[0])
		}
		assertNoCatalogWord(t, selector.inputLabels[0])
		if setup.maxOutput.mode != capModeClear || setup.maxOutput.value != 8192 {
			t.Fatalf("answer = %+v, want clear at default==clear value 8192", setup.maxOutput)
		}
		rep, err := process.Execute(rt(cfg), setup.options())
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapMaxOutput != nil {
			t.Fatalf("DB cap_max_output = %v, want cleared", row.CapMaxOutput)
		}
		if got := llm.OutputTokenCap(row.Provider, row.Model, 0); int64(got) != 8192 {
			t.Fatalf("OutputTokenCap after clear = %d, want 8192 (== output)", got)
		}
		assertWireMaxTokens(t, row, 8192)
	})

	t.Run("unknown model defaults to 32000 with no Maximum and runs 32000", func(t *testing.T) {
		installTokenLimitCatalog(t, `{}`)
		selector := &fakeSelector{}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "unknown-output-model", "https://api.openai.com/v1")
		setup.apiKey = "sk-local-test"
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if selector.inputDefaults[0] != "32000" || !strings.Contains(selector.inputLabels[0], "Default 32000.") ||
			strings.Contains(selector.inputLabels[0], "Maximum") {
			t.Fatalf("prefill=%q title=%q, want Default 32000 and no Maximum", selector.inputDefaults[0], selector.inputLabels[0])
		}
		assertNoCatalogWord(t, selector.inputLabels[0])
		rep, err := process.Execute(rt(cfg), setup.options())
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if got := llm.OutputTokenCap(row.Provider, row.Model, 0); int64(got) != 32000 {
			t.Fatalf("OutputTokenCap for unknown = %d, want 32000", got)
		}
		assertWireMaxTokens(t, row, 32000)
	})
}

// A setup whose token-limit pages were never answered states nothing about
// them: options() leaves both pointers nil and both clears false, which is the
// nil-preserves-the-stored-row contract every non-interactive caller relies on.
func TestTUICapsUnansweredOptionsLeaveStoredRowAlone(t *testing.T) {
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := apiKeyEffortSetup(cfg, "openai", "gpt-5", "https://api.openai.com/v1")
	defer setup.closeState()
	opts := setup.options()
	if opts.CapContextWindow != nil || opts.CapMaxOutput != nil || opts.ClearCapContextWindow || opts.ClearCapMaxOutput {
		t.Fatalf("options = %+v, want no token-limit answer", opts)
	}
}

// A custom model's limits are read through the catalog provider it named —
// the same llm.LookupCatalogFor the gateway's model form asks. Exact values
// prefill and save without snapping; a stored 64000 row runs capped at 8192.
func TestTUICustomFlowUsesCatalogProviderForTokenCaps(t *testing.T) {
	installTokenLimitCatalog(t, `{
		"alibaba/qwen3.5-plus": {"id": "alibaba/qwen3.5-plus", "limit": {"context": 131072, "output": 8192}}
	}`)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}
	seed := func(t *testing.T, cfg PromptConfig) {
		t.Helper()
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: appcfg.CustomProvider, Model: "qwen3.5-plus", BaseURL: "https://api.example.com/v1",
			APIPath: appcfg.APIPathChatCompletions, APIKey: strPtrTUI("sk-vendor"),
			CatalogProvider:  strPtrTUI("alibaba"),
			CapContextWindow: int64PtrTUI(15000), CapMaxOutput: int64PtrTUI(64000),
		})
	}
	capInputIndex := func(t *testing.T, labels []string, prefix string) int {
		t.Helper()
		for i, label := range labels {
			if strings.HasPrefix(label, prefix) {
				return i
			}
		}
		t.Fatalf("input pages %v missing %s", labels, prefix)
		return -1
	}

	t.Run("entering the default values clears the stored overrides", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{subagentsNo},
			inputs:   []string{"131072", "8192"},
			confirms: []bool{false, true}, // no connection test; replace the stored key
		}
		cfg := setupTestConfig(t, selector)
		seed(t, cfg)
		cfg = withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "qwen3.5-plus", catalogProvider: "alibaba",
		})
		opts, ok, err := PromptMainLLMSetup(cfg)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		contextIdx := capInputIndex(t, selector.inputLabels, "Context window\n")
		maxIdx := capInputIndex(t, selector.inputLabels, "Max output\n")
		if maxIdx != contextIdx+1 {
			t.Fatalf("input pages = %v, want Context window then Max output adjacent", selector.inputLabels)
		}
		if got := selector.inputDefaults[contextIdx]; got != "15000" {
			t.Fatalf("context prefill = %q, want exact stored 15000 (no snapping)", got)
		}
		if got := selector.inputDefaults[maxIdx]; got != "8192" {
			t.Fatalf("max output prefill = %q, want capped effective 8192 for stored 64000", got)
		}
		if opts.CapContextWindow != nil || !opts.ClearCapContextWindow ||
			opts.CapMaxOutput != nil || !opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want both default limits cleared", opts)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapContextWindow != nil || row.CapMaxOutput != nil {
			t.Fatalf("row window = %v output = %v, want both overrides cleared", row.CapContextWindow, row.CapMaxOutput)
		}
		facts := selector.reviewFacts[len(selector.reviewFacts)-1]
		if !containsFact(facts, "Context window", "131072") || !containsFact(facts, "Max output", "8192") {
			t.Fatalf("review facts = %+v, want exact Context window 131072 and Max output 8192", facts)
		}
	})

	t.Run("an exact value below the maximum writes that exact override", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{subagentsNo},
			inputs:   []string{"64000", "4000"},
			confirms: []bool{false}, // no connection test
		}
		cfg := setupTestConfig(t, selector)
		cfg = withCustomAnswers(cfg, customAnswers{
			baseURL: "https://api.example.com/v1", protocol: "OpenAI Chat Completions",
			key: "sk-vendor", model: "qwen3.5-plus", catalogProvider: "alibaba",
		})
		opts, ok, err := PromptMainLLMSetup(cfg)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.CapContextWindow == nil || *opts.CapContextWindow != 64000 || opts.ClearCapContextWindow ||
			opts.CapMaxOutput == nil || *opts.CapMaxOutput != 4000 || opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want exact 64000 context and 4000 output overrides", opts)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		assertRuntimeTokenLimits(t, row, 64000, 4000)
	})

	t.Run("a stored 64000 override keeps the DB row and runs at 8192", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{inputs: []string{"60000"}})
		seed(t, cfg)
		setup := newLLMSetup(cfg)
		setup.setChoice(customChoice())
		setup.model, setup.baseURL, setup.apiPath = "qwen3.5-plus", "https://api.example.com/v1", appcfg.APIPathChatCompletions
		setup.apiKey, setup.catalogProvider = "sk-vendor", "alibaba"
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		// Max output never answered: Options leaves its fields unset, so the
		// stored 64000 override is not rewritten.
		rep, err := process.Execute(rt(cfg), setup.options())
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapMaxOutput == nil || *row.CapMaxOutput != 64000 {
			t.Fatalf("DB cap_max_output = %v, want the untouched 64000 override", row.CapMaxOutput)
		}
		assertRuntimeTokenLimits(t, row, 60000, 8192)

		// And the Chat Completions wire request itself carries max_tokens 8192.
		assertWireMaxTokens(t, row, 8192)
	})
}

// Re-running the flow over a row that stores overrides opens both pages on the
// exact stored values; entering the default numbers clears the row's columns
// back to nil, and entering other exact values writes those exact counts.
func TestTUIContextWindowAndMaxOutputClearOldOverride(t *testing.T) {
	installTokenLimitCatalog(t, `{
		"openai/limits-model": {"id": "openai/limits-model", "limit": {"context": 128000, "output": 32768}}
	}`)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}
	seed := func(t *testing.T, cfg PromptConfig) {
		t.Helper()
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "limits-model", BaseURL: "https://api.openai.com/v1",
			APIKey:           strPtrTUI("sk-old"),
			CapContextWindow: int64PtrTUI(64000), CapMaxOutput: int64PtrTUI(30000),
		})
	}

	t.Run("entering the default values clears both columns", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{"OpenAI", "limits-model", subagentsNo},
			inputs:   []string{"sk-live", "128000", "32000"},
			confirms: []bool{false, true}, // no connection test; replace the stored key
		}
		cfg := setupTestConfig(t, selector)
		seed(t, cfg)
		opts, ok, err := PromptMainLLMSetup(cfg)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if got := selector.inputDefaults[1]; got != "64000" {
			t.Fatalf("context prefill = %q, want stored 64000", got)
		}
		if got := selector.inputDefaults[2]; got != "30000" {
			t.Fatalf("max output prefill = %q, want stored 30000", got)
		}
		if opts.CapContextWindow != nil || !opts.ClearCapContextWindow ||
			opts.CapMaxOutput != nil || !opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want both stored overrides cleared", opts)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapContextWindow != nil || row.CapMaxOutput != nil {
			t.Fatalf("row window = %v output = %v, want both cleared", row.CapContextWindow, row.CapMaxOutput)
		}
		assertRuntimeTokenLimits(t, row, 128000, 0)
		assertWireMaxTokens(t, row, 32000)
		assertNoCatalogWord(t, selector.inputLabels[1], selector.inputLabels[2])
	})

	t.Run("exact values write their exact counts without snapping", func(t *testing.T) {
		selector := &fakeSelector{
			selects:  []string{"OpenAI", "limits-model", subagentsNo},
			inputs:   []string{"sk-live", "65001", "16003"},
			confirms: []bool{false, true},
		}
		cfg := setupTestConfig(t, selector)
		seed(t, cfg)
		opts, ok, err := PromptMainLLMSetup(cfg)
		if err != nil || !ok {
			t.Fatalf("configure err=%v ok=%t", err, ok)
		}
		if opts.ClearCapContextWindow || opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want overrides rather than clears", opts)
		}
		if opts.CapContextWindow == nil || *opts.CapContextWindow != 65001 ||
			opts.CapMaxOutput == nil || *opts.CapMaxOutput != 16003 {
			t.Fatalf("options window = %v output = %v, want exact 65001 and 16003", opts.CapContextWindow, opts.CapMaxOutput)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		assertRuntimeTokenLimits(t, row, 65001, 16003)
		facts := selector.reviewFacts[len(selector.reviewFacts)-1]
		if !containsFact(facts, "Context window", "65001") || !containsFact(facts, "Max output", "16003") {
			t.Fatalf("review facts = %+v, want exact 65001 and 16003", facts)
		}
	})
}

// keepStored survives only for a stored Max output above the catalog maximum:
// its prefill is the capped effective value, accepting it leaves Options and DB
// untouched, while Review and runtime use the effective ceiling.
func TestTUICapsKeepStoredOverLimitPrefill(t *testing.T) {
	installTokenLimitCatalog(t, `{
		"zhipuai/glm-5.4": {"id": "zhipuai/glm-5.4", "limit": {"context": 1000000, "output": 131072}}
	}`)
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}
	seed := func(t *testing.T, cfg PromptConfig) {
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "zhipuai", Model: "glm-5.4", BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
			APIKey: strPtrTUI("sk-old"), CapMaxOutput: int64PtrTUI(256000),
		})
	}

	t.Run("accepting the capped prefill keeps DB 256000 and runs at 131072", func(t *testing.T) {
		cfg := setupTestConfig(t, &fakeSelector{})
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "zhipuai", "glm-5.4", "https://open.bigmodel.cn/api/coding/paas/v4")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		selector := cfg.Selector.(*fakeSelector)
		if got := selector.inputDefaults[0]; got != "131072" {
			t.Fatalf("max output prefill = %q, want capped effective 131072, not stored 256000", got)
		}
		if !strings.Contains(selector.inputLabels[0], "Default 131072. Maximum 131072.") {
			t.Fatalf("max output title = %q, want Default 131072. Maximum 131072.", selector.inputLabels[0])
		}
		assertNoCatalogWord(t, selector.inputLabels[0])
		if setup.maxOutput.mode != capModeKeepStored || setup.maxOutput.value != 131072 {
			t.Fatalf("answer = %+v, want keepStored at 131072", setup.maxOutput)
		}
		if opts := setup.options(); opts.CapMaxOutput != nil || opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want Max output fields unset", opts)
		}
		// Repeating Enter on the same value keeps the previous mode.
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("second promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.mode != capModeKeepStored || setup.maxOutput.value != 131072 {
			t.Fatalf("repeat answer = %+v, want keepStored preserved", setup.maxOutput)
		}
		rep, err := process.Execute(rt(cfg), setup.options())
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapMaxOutput == nil || *row.CapMaxOutput != 256000 {
			t.Fatalf("DB cap_max_output = %v, want stored 256000 unchanged", row.CapMaxOutput)
		}
		assertRuntimeTokenLimits(t, row, 1000000, 131072)
		assertWireMaxTokens(t, row, 131072)
		if facts := setup.reviewFacts(); !containsFact(facts, "Max output", "131072") {
			t.Fatalf("review facts = %+v, want exact Max output 131072", facts)
		}
	})

	t.Run("a different second value becomes an exact override", func(t *testing.T) {
		selector := &fakeSelector{inputs: []string{"", "131071"}}
		cfg := setupTestConfig(t, selector)
		seed(t, cfg)
		setup := apiKeyEffortSetup(cfg, "zhipuai", "glm-5.4", "https://open.bigmodel.cn/api/coding/paas/v4")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("first promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.mode != capModeKeepStored {
			t.Fatalf("first answer mode = %s, want keepStored", setup.maxOutput.mode)
		}
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("second promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.mode != capModeOverride || setup.maxOutput.value != 131071 {
			t.Fatalf("second answer = %+v, want 131071 override", setup.maxOutput)
		}
		if opts := setup.options(); opts.CapMaxOutput == nil || *opts.CapMaxOutput != 131071 {
			t.Fatalf("options CapMaxOutput = %v, want 131071", opts.CapMaxOutput)
		}
	})
}

// Context Maximum equals its default (catalog context or 1M): input above
// Maximum is rejected on the page. An over-limit stored Context opens on the
// capped Maximum and accepting it writes an explicit Maximum override.
func TestTUICapContextMaximumAndOverLimitStored(t *testing.T) {
	rt := func(cfg PromptConfig) process.Context {
		return process.Context{Home: cfg.Home, ConfigPath: cfg.ConfigPath, Config: appcfg.Root{}}
	}

	t.Run("Context rejects values above Maximum without any Catalog word", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"openai/ctx-model": {"id": "openai/ctx-model", "limit": {"context": 131072, "output": 32768}}}`)
		selector := &fakeSelector{inputs: []string{"2000000", "2M", "65536"}}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "ctx-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if len(selector.inputLabels) != 3 || selector.inputDefaults[0] != "131072" ||
			selector.inputDefaults[1] != "2000000" || selector.inputDefaults[2] != "2M" {
			t.Fatalf("Input calls labels=%v defaults=%v, want two rejected over-limit drafts then accept", selector.inputLabels, selector.inputDefaults)
		}
		if !strings.Contains(selector.inputLabels[0], "Default 131072. Maximum 131072.") {
			t.Fatalf("initial Context title = %q, want Default 131072. Maximum 131072.", selector.inputLabels[0])
		}
		for _, title := range selector.inputLabels[1:] {
			if !strings.Contains(title, "exceeds the maximum 131072. Enter a smaller value, or 131072 for the default.") {
				t.Fatalf("Context over-limit title = %q, want exceeds the maximum 131072 reason", title)
			}
		}
		assertNoCatalogWord(t, selector.inputLabels...)
		if setup.contextWindow.mode != capModeOverride || setup.contextWindow.value != 65536 {
			t.Fatalf("answer = %+v, want accepted 65536 override", setup.contextWindow)
		}
	})

	t.Run("stored Context above Maximum accepts explicit Maximum override", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"openai/ctx-model": {"id": "openai/ctx-model", "limit": {"context": 131072, "output": 32768}}}`)
		selector := &fakeSelector{}
		cfg := setupTestConfig(t, selector)
		seedEffortRow(t, cfg, process.LLMModelInput{
			Provider: "openai", Model: "ctx-model", BaseURL: "https://api.openai.com/v1",
			APIKey: strPtrTUI("sk-old"), CapContextWindow: int64PtrTUI(150000),
		})
		setup := apiKeyEffortSetup(cfg, "openai", "ctx-model", "https://api.openai.com/v1")
		setup.apiKey = "sk-local-test"
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if got := selector.inputDefaults[0]; got != "131072" {
			t.Fatalf("context prefill = %q, want capped Maximum 131072 for stored 150000", got)
		}
		assertNoCatalogWord(t, selector.inputLabels[0])
		if setup.contextWindow.mode != capModeOverride || setup.contextWindow.value != 131072 {
			t.Fatalf("answer = %+v, want explicit override 131072 (not keepStored or clear)", setup.contextWindow)
		}
		opts := setup.options()
		if opts.CapContextWindow == nil || *opts.CapContextWindow != 131072 || opts.ClearCapContextWindow {
			t.Fatalf("Options CapContextWindow = %v clear=%t, want explicit 131072 override", opts.CapContextWindow, opts.ClearCapContextWindow)
		}
		rep, err := process.Execute(rt(cfg), opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		row := readRow(t, cfg, rep.ModelID)
		if row.CapContextWindow == nil || *row.CapContextWindow != 131072 {
			t.Fatalf("DB cap_context_window = %v, want explicit 131072", row.CapContextWindow)
		}
		assertRuntimeTokenLimits(t, row, 131072, 0)
		if facts := setup.reviewFacts(); !containsFact(facts, "Context window", "131072") {
			t.Fatalf("review facts = %+v, want Context window 131072", facts)
		}
	})
}

// Without a catalog entry, Context defaults to 1000000 and Max output to
// 32000 with no declared maximum; accepting the defaults clears overrides.
func TestTUIContextWindowDefaultsWithoutCatalog(t *testing.T) {
	installTokenLimitCatalog(t, `{}`)
	cfg := setupTestConfig(t, &fakeSelector{})
	setup := apiKeyEffortSetup(cfg, "openai", "never-described-model", "https://api.openai.com/v1")
	defer setup.closeState()
	if ok, err := setup.promptContextWindow(); err != nil || !ok {
		t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
	}
	if ok, err := setup.promptMaxOutput(); err != nil || !ok {
		t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
	}
	selector := cfg.Selector.(*fakeSelector)
	if got := selector.inputDefaults[0]; got != "1000000" {
		t.Fatalf("context prefill = %q, want 1000000", got)
	}
	if !strings.Contains(selector.inputLabels[0], "Default 1000000. Maximum 1000000.") {
		t.Fatalf("context title = %q, want Default 1000000. Maximum 1000000.", selector.inputLabels[0])
	}
	if got := selector.inputDefaults[1]; got != "32000" {
		t.Fatalf("max output prefill = %q, want 32000 (not 1M)", got)
	}
	if !strings.Contains(selector.inputLabels[1], "Default 32000.") || strings.Contains(selector.inputLabels[1], "Maximum") {
		t.Fatalf("max output title = %q, want Default 32000 and no Maximum", selector.inputLabels[1])
	}
	assertNoCatalogWord(t, selector.inputLabels...)
	opts := setup.options()
	if opts.CapContextWindow != nil || opts.CapMaxOutput != nil {
		t.Fatalf("options = %+v, want no override written for the defaults", opts)
	}
	if !opts.ClearCapContextWindow || !opts.ClearCapMaxOutput {
		t.Fatalf("options clear = %t/%t, want both accepted defaults to clear", opts.ClearCapContextWindow, opts.ClearCapMaxOutput)
	}
	if facts := setup.reviewFacts(); !containsFact(facts, "Context window", "1000000") || !containsFact(facts, "Max output", "32000") {
		t.Fatalf("review facts = %+v, want exact 1000000 and 32000", facts)
	}
}

// Max output page text echoes Default == Maximum == declared output when
// declared, and Default 32000 with no Maximum clause when undeclared; neither
// ever contains the word Catalog (any case).
func TestTUICapMaxOutputPageDefaultAndMaximumText(t *testing.T) {
	for _, tc := range []struct {
		name, catalog string
		wantPrefill   string
		wantHead      string
		wantMaximum   bool
	}{
		{"output 131072 defaults to 131072", `{"openai/p": {"id":"openai/p","limit":{"context":1000000,"output":131072}}}`, "131072", "Default 131072. Maximum 131072.", true},
		{"output 8192 defaults to 8192", `{"openai/p": {"id":"openai/p","limit":{"context":128000,"output":8192}}}`, "8192", "Default 8192. Maximum 8192.", true},
		{"unknown model defaults to 32000 without Maximum", `{}`, "32000", "Default 32000.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installTokenLimitCatalog(t, tc.catalog)
			cfg := setupTestConfig(t, &fakeSelector{})
			model := "p"
			if tc.catalog == `{}` {
				model = "mystery-model"
			}
			setup := apiKeyEffortSetup(cfg, "openai", model, "https://api.openai.com/v1")
			defer setup.closeState()
			if ok, err := setup.promptMaxOutput(); err != nil || !ok {
				t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
			}
			selector := cfg.Selector.(*fakeSelector)
			title := selector.inputLabels[0]
			if got := selector.inputDefaults[0]; got != tc.wantPrefill {
				t.Fatalf("prefill = %q, want %s", got, tc.wantPrefill)
			}
			if !strings.Contains(title, tc.wantHead) {
				t.Fatalf("title = %q, want %s", title, tc.wantHead)
			}
			if !tc.wantMaximum && strings.Contains(title, "Maximum") {
				t.Fatalf("title = %q, want no Maximum clause", title)
			}
			assertNoCatalogWord(t, title)
		})
	}
}

// Invalid drafts stay on the page, show the reason and come back as the next
// defaultValue; neither they nor a subsequent Esc write an answer.
func TestTUICapInvalidDraftReasksAndEscDoesNotWrite(t *testing.T) {
	installTokenLimitCatalog(t, `{"openai/invalid-model": {"id": "openai/invalid-model", "limit": {"context": 128000, "output": 131072}}}`)

	t.Run("each syntax error re-asks with the rejected draft then saves the valid answer", func(t *testing.T) {
		for _, bad := range []string{"0", "-5", "1.5", "abc", "10B"} {
			selector := &fakeSelector{inputs: []string{bad, "40001"}}
			cfg := setupTestConfig(t, selector)
			setup := apiKeyEffortSetup(cfg, "openai", "invalid-model", "https://api.openai.com/v1")
			if ok, err := setup.promptMaxOutput(); err != nil || !ok {
				t.Fatalf("input %q: promptMaxOutput ok=%t err=%v", bad, ok, err)
			}
			if len(selector.inputLabels) != 2 || selector.inputDefaults[1] != bad {
				t.Fatalf("input %q: labels=%v defaults=%v, want retry defaulting to rejected draft", bad, selector.inputLabels, selector.inputDefaults)
			}
			if !strings.Contains(selector.inputLabels[1], capTokenSyntaxMessage) {
				t.Fatalf("input %q: retry title = %q, want syntax reason", bad, selector.inputLabels[1])
			}
			if setup.maxOutput.value != 40001 || setup.maxOutput.mode != capModeOverride {
				t.Fatalf("input %q: answer = %+v, want 40001 override", bad, setup.maxOutput)
			}
			setup.closeState()
		}
	})

	t.Run("invalid attempts never write the answer and a later Esc writes nothing", func(t *testing.T) {
		w := &wizardSelector{inputs: []string{"bad", "0"}}
		cfg := setupTestConfig(t, w)
		setup := apiKeyEffortSetup(cfg, "openai", "invalid-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v, want Esc after invalid drafts to return ok=false", ok, err)
		}
		if len(w.inputLabels) != 3 || w.inputDefaults[1] != "bad" || w.inputDefaults[2] != "0" {
			t.Fatalf("wizard Input calls = %v defaults %v, want two re-asks carrying drafts", w.inputLabels, w.inputDefaults)
		}
		if !strings.Contains(w.inputLabels[1], capTokenSyntaxMessage) || !strings.Contains(w.inputLabels[2], capTokenSyntaxMessage) {
			t.Fatalf("re-ask titles = %v, want visible syntax reason", w.inputLabels)
		}
		if setup.maxOutput.answered {
			t.Fatalf("invalid input polluted answer: %+v", setup.maxOutput)
		}
		if opts := setup.options(); opts.CapMaxOutput != nil || opts.ClearCapMaxOutput {
			t.Fatalf("options = %+v, want nothing written after Esc", opts)
		}
	})
}

// backtrackSelector and effortBackSelector route Input through page tracking,
// so Esc on an Input cap page steps back without writing its answer.
func TestTUICapBacktrackAndEffortBackSelectors(t *testing.T) {
	installTokenLimitCatalog(t, `{"openai/nav-model": {"id": "openai/nav-model", "limit": {"context": 128000, "output": 131072}}}`)

	t.Run("backtrackSelector forwards Input and steps back on Esc", func(t *testing.T) {
		selector := &backtrackSelector{
			fakeSelector: fakeSelector{inputs: []string{"64000"}},
			backAt:       map[string]int{"Max output": 1},
		}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "nav-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if ok, err := setup.promptMaxOutput(); err != nil || ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v, want Esc from backtrackSelector", ok, err)
		}
		if got := strings.Join(selector.pages, " → "); got != "Context window → Max output" {
			t.Fatalf("backtrack pages = %q, want Context window → Max output", got)
		}
		if setup.contextWindow.value != 64000 || setup.maxOutput.answered {
			t.Fatalf("answers = context %+v max %+v, want context 64000 and no max answer", setup.contextWindow, setup.maxOutput)
		}
	})

	t.Run("effortBackSelector steps back on Max output Input", func(t *testing.T) {
		selector := &effortBackSelector{backAt: map[string]int{"Max output": 1}}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "nav-model", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v, want Esc from effortBackSelector", ok, err)
		}
		if !slices.Equal(selector.pages, []string{"Max output"}) || setup.maxOutput.answered {
			t.Fatalf("pages=%v answered=%t, want Max output visited and unanswered", selector.pages, setup.maxOutput.answered)
		}
	})
}

// A token-limit answer belongs to one model, endpoint and catalog provider:
// changing any of them opens the Input on the new target's default prefill
// rather than inheriting the answer.
func TestTUICapsIdentityResetsOnModelOrEndpointChange(t *testing.T) {
	t.Run("changing the model resets the prefill", func(t *testing.T) {
		installTokenLimitCatalog(t, `{
			"openai/model-a": {"id": "openai/model-a", "limit": {"context": 128000, "output": 32768}},
			"openai/model-b": {"id": "openai/model-b", "limit": {"context": 64000, "output": 8192}}
		}`)
		selector := &fakeSelector{inputs: []string{"16000"}}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "model-a", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if setup.contextWindow.mode != capModeOverride || setup.contextWindow.value != 16000 {
			t.Fatalf("answer = %+v, want the 16000 override", setup.contextWindow)
		}
		setup.model = "model-b"
		if _, ok := setup.answeredCap(capContextWindow, setup.effortTargetFor()); ok {
			t.Fatal("model-b inherited model-a's context-window answer")
		}
		selector.inputs = []string{"32000"}
		selector.inputIdx = 0
		selector.inputLabels, selector.inputDefaults = nil, nil
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("second promptContextWindow ok=%t err=%v", ok, err)
		}
		if got := selector.inputDefaults[0]; got != "64000" {
			t.Fatalf("prefill on model-b = %q, want model-b's default 64000", got)
		}
		if setup.contextWindow.mode != capModeOverride || setup.contextWindow.value != 32000 {
			t.Fatalf("answer = %+v, want model-b's 32000 override", setup.contextWindow)
		}
	})

	t.Run("changing the endpoint resets the prefill", func(t *testing.T) {
		installTokenLimitCatalog(t, `{"openai/model-a": {"id": "openai/model-a", "limit": {"context": 128000, "output": 32768}}}`)
		selector := &fakeSelector{inputs: []string{"16000"}}
		cfg := setupTestConfig(t, selector)
		setup := apiKeyEffortSetup(cfg, "openai", "model-a", "https://api.openai.com/v1")
		defer setup.closeState()
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
		}
		if setup.maxOutput.mode != capModeOverride || setup.maxOutput.value != 16000 {
			t.Fatalf("answer = %+v, want the 16000 override", setup.maxOutput)
		}
		setup.baseURL = "https://api2.openai.com/v1"
		selector.inputs = nil
		selector.inputLabels, selector.inputDefaults = nil, nil
		if ok, err := setup.promptMaxOutput(); err != nil || !ok {
			t.Fatalf("second promptMaxOutput ok=%t err=%v", ok, err)
		}
		if got := selector.inputDefaults[0]; got != "32768" {
			t.Fatalf("prefill on the new endpoint = %q, want declared output default 32768", got)
		}
		if setup.maxOutput.mode != capModeOverride || setup.maxOutput.value != 32768 {
			t.Fatalf("answer = %+v, want override 32768 (clear value is 32000)", setup.maxOutput)
		}
	})

	t.Run("changing the catalog provider resets the prefill", func(t *testing.T) {
		installTokenLimitCatalog(t, `{
			"alibaba/qwen3.5-plus": {"id": "alibaba/qwen3.5-plus", "limit": {"context": 131072, "output": 8192}},
			"moonshot/qwen3.5-plus": {"id": "moonshot/qwen3.5-plus", "limit": {"context": 200000, "output": 8192}}
		}`)
		selector := &fakeSelector{inputs: []string{"16000"}}
		cfg := setupTestConfig(t, selector)
		setup := newLLMSetup(cfg)
		setup.setChoice(customChoice())
		setup.model, setup.baseURL = "qwen3.5-plus", "https://api.example.com/v1"
		setup.apiPath = appcfg.APIPathChatCompletions
		setup.catalogProvider = "alibaba"
		defer setup.closeState()
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
		}
		if setup.contextWindow.mode != capModeOverride || setup.contextWindow.value != 16000 {
			t.Fatalf("answer = %+v, want the 16000 override", setup.contextWindow)
		}
		setup.catalogProvider = "moonshot"
		if _, ok := setup.answeredCap(capContextWindow, setup.effortTargetFor()); ok {
			t.Fatal("the other catalog provider inherited the answer")
		}
		selector.inputs = nil
		selector.inputLabels, selector.inputDefaults = nil, nil
		if ok, err := setup.promptContextWindow(); err != nil || !ok {
			t.Fatalf("second promptContextWindow ok=%t err=%v", ok, err)
		}
		if got := selector.inputDefaults[0]; got != "200000" {
			t.Fatalf("prefill under moonshot = %q, want moonshot's default 200000", got)
		}
		if setup.contextWindow.mode != capModeClear || setup.contextWindow.value != 200000 {
			t.Fatalf("answer = %+v, want moonshot's default 200000 clear", setup.contextWindow)
		}
	})
}

// A subscription's flow never asks the two token-limit pages and its review
// keeps the listing's own facts.
func TestTUISubscriptionFlowSkipsTokenCaps(t *testing.T) {
	setup := subscriptionEffortSetup(t, setupTestConfig(t, &fakeSelector{}), subscription.Offer{
		Subscription: "chatgpt", Provider: "chatgpt", Model: "gpt-future",
		BaseURL: openai.CodexBaseURL, APIPath: "/responses",
		ContextWindow: 500000, MaxOutputTokens: 128000,
		Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium",
	})
	defer setup.closeState()
	pages := setup.flowPages()
	if slices.Contains(pages, setupPageContextWindow) || slices.Contains(pages, setupPageMaxOutput) {
		t.Fatalf("flowPages = %v, want no token-limit pages for a subscription", pages)
	}
	facts := map[string]string{}
	for _, fact := range setup.reviewFacts() {
		facts[fact.Label] = fact.Value
	}
	if _, ok := facts["Context window"]; ok {
		t.Fatalf("review facts = %+v, want no Context window line for a subscription", facts)
	}
	if _, ok := facts["Max output"]; ok {
		t.Fatalf("review facts = %+v, want no Max output line for a subscription", facts)
	}
	if facts["Model data"] != "500k window, out 128k" {
		t.Fatalf("review Model data = %q, want the listing's own line", facts["Model data"])
	}
}

// Review shows the exact integer strings of the answers (or defaults for an
// unanswered page), never rounded K/M labels.
func TestTUICapReviewShowsExactIntegers(t *testing.T) {
	installTokenLimitCatalog(t, `{"openai/review-model": {"id": "openai/review-model", "limit": {"context": 128000, "output": 131072}}}`)
	selector := &fakeSelector{inputs: []string{"96001", "131071"}}
	cfg := setupTestConfig(t, selector)
	setup := apiKeyEffortSetup(cfg, "openai", "review-model", "https://api.openai.com/v1")
	defer setup.closeState()
	if ok, err := setup.promptContextWindow(); err != nil || !ok {
		t.Fatalf("promptContextWindow ok=%t err=%v", ok, err)
	}
	if ok, err := setup.promptMaxOutput(); err != nil || !ok {
		t.Fatalf("promptMaxOutput ok=%t err=%v", ok, err)
	}
	facts := setup.reviewFacts()
	if !containsFact(facts, "Context window", "96001") || !containsFact(facts, "Max output", "131071") {
		t.Fatalf("review facts = %+v, want exact 96001 and 131071 (no rounding)", facts)
	}
}

// assertNoCatalogWord pins the owner rule that no user-visible cap-page text
// contains "Catalog" in any case.
func assertNoCatalogWord(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(strings.ToLower(text), "catalog") {
			t.Fatalf("user-visible text contains catalog: %q", text)
		}
	}
}

// assertWireMaxTokens projects the stored row the way the runtime does and
// runs one Chat Completions request against a local httptest server, asserting
// the max_tokens on the wire equals want.
func assertWireMaxTokens(t *testing.T, row state.LLMModel, want int64) {
	t.Helper()
	configRow, err := row.ConfigRow()
	if err != nil {
		t.Fatalf("config row: %v", err)
	}
	projected := appcfg.ProviderFromModelRow(configRow)
	bodyCh := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodyCh <- b
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	llmClient, err := run.NewLLMFromYAML(&run.LLMProviderYAML{
		Provider: projected.Provider, Model: projected.Model, APIKey: "sk-vendor",
		BaseURL: srv.URL, APIPath: appcfg.APIPathChatCompletions, MaxOutputTokens: projected.MaxOutputTokens,
	})
	if err != nil {
		t.Fatalf("NewLLMFromYAML: %v", err)
	}
	_, _ = llmClient.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	body := <-bodyCh
	var reqBody struct {
		MaxTokens int64 `json:"max_tokens"`
	}
	if err := json.Unmarshal(body, &reqBody); err != nil || reqBody.MaxTokens != want {
		t.Fatalf("wire max_tokens = %d (err %v, body %s), want %d", reqBody.MaxTokens, err, body, want)
	}
}

// assertRuntimeTokenLimits proves the stored row's token limits are what the
// runtime reads: the output budget through the config projection and
// llm.OutputTokenCap, the context window through the row's own catalog
// override lookup. wantOutput 0 asserts the row carries no output override.
func assertRuntimeTokenLimits(t *testing.T, row state.LLMModel, wantWindow, wantOutput int64) {
	t.Helper()
	configRow, err := row.ConfigRow()
	if err != nil {
		t.Fatalf("config row: %v", err)
	}
	projected := appcfg.ProviderFromModelRow(configRow)
	if projected.MaxOutputTokens != wantOutput {
		t.Fatalf("runtime output budget = %d, want %d", projected.MaxOutputTokens, wantOutput)
	}
	if wantOutput > 0 {
		if got := llm.OutputTokenCap(row.Provider, row.Model, projected.MaxOutputTokens); int64(got) != wantOutput {
			t.Fatalf("llm.OutputTokenCap = %d, want the row's override %d", got, wantOutput)
		}
	}
	byRow := map[string]llm.ModelOverride{}
	override, hasOverride := state.ModelOverrideFromCaps(configRow.Caps, configRow.CatalogProvider, configRow.Model)
	if hasOverride {
		byRow[row.ID] = override
	}
	llm.SetModelOverrides(byRow, nil)
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })
	hit, ok := llm.LookupRow(row.ID, row.Provider, row.Model)
	if !ok {
		t.Fatalf("LookupRow(%q, %s, %s) missed", row.ID, row.Provider, row.Model)
	}
	if hit.ContextWindow != wantWindow {
		t.Fatalf("LookupRow context window = %d, want %d", hit.ContextWindow, wantWindow)
	}
}

// endpointCaptureSelector records the endpoint sub-page call on its capability
// method and answers home SelectRich calls from a scripted sequence of indices.
type endpointCaptureSelector struct {
	*fakeSelector
	homeIdx    []int
	homeCalls  int
	epLabel    string
	epItems    []SelectItem
	epDefault  int
	epCalls    int
	epAnswer   int
	epAnswerOK bool
}

func (s *endpointCaptureSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if s.homeCalls >= len(s.homeIdx) {
		return -1, false, nil
	}
	idx := s.homeIdx[s.homeCalls]
	s.homeCalls++
	if idx < 0 || idx >= len(items) {
		return -1, false, nil
	}
	return idx, true, nil
}

func (s *endpointCaptureSelector) SelectEndpointPage(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	s.epCalls++
	s.epLabel = label
	s.epItems = append([]SelectItem(nil), items...)
	s.epDefault = defaultIdx
	return s.epAnswer, s.epAnswerOK, nil
}

// Owner 2026-12-23 approved opt1: plan group headings, short region labels,
// accent protocol tags and full request URLs — and Key page left as it was.
func TestEndpointSubPageShapeAndSelectionMapping(t *testing.T) {
	var zaiGroup providerGroup
	for _, g := range providerGroups {
		if g.Label == "Z.AI" {
			zaiGroup = g
		}
	}
	if len(zaiGroup.Options) != 6 {
		t.Fatalf("Z.AI group has %d options, want 6", len(zaiGroup.Options))
	}
	choices := orderedEndpointChoices(zaiGroup.Options)
	want := []struct {
		label, proto, category, url, tail string
	}{
		{"Global", "OpenAI", "Standard", "https://api.z.ai/api/paas/v4/chat/completions", "/chat/completions"},
		{"China", "OpenAI", "Standard", "https://open.bigmodel.cn/api/paas/v4/chat/completions", "/chat/completions"},
		{"Global", "Anthropic", "Coding Plan", "https://api.z.ai/api/anthropic/v1/messages", "/v1/messages"},
		{"Global", "OpenAI", "Coding Plan", "https://api.z.ai/api/coding/paas/v4/chat/completions", "/chat/completions"},
		{"China", "Anthropic", "Coding Plan", "https://open.bigmodel.cn/api/anthropic/v1/messages", "/v1/messages"},
		{"China", "OpenAI", "Coding Plan", "https://open.bigmodel.cn/api/coding/paas/v4/chat/completions", "/chat/completions"},
	}
	for i, w := range want {
		it := providerEndpointSelectItem(choices[i])
		if it.Label != w.label || it.Protocol != w.proto || it.Category != w.category || it.Description != w.url || it.ElideTail != w.tail {
			t.Fatalf("item %d = %+v, want label=%q proto=%q category=%q url=%q tail=%q", i, it, w.label, w.proto, w.category, w.url, w.tail)
		}
		if strings.Contains(it.Label, "(") || strings.Contains(it.Label, "·") || strings.Contains(it.Description, "·") {
			t.Fatalf("item %d carries a parenthetical or connector: %+v", i, it)
		}
		// The URL the row shows is the request URL the choice actually saves.
		s := newLLMSetup(setupTestConfig(t, &fakeSelector{}))
		s.setChoice(choices[i])
		if got := optionsRequestURL(s.options()); got != it.Description {
			t.Fatalf("item %d display URL %q != saved request URL %q", i, it.Description, got)
		}
		if got := s.apiKeyLabel(); got != "Z.AI API key\nSaved on this machine only." {
			t.Fatalf("key page label changed: %q", got)
		}
		s.closeState()
	}

	// Picking index 5 in the reordered list selects choices[5] (Coding Plan
	// China OpenAI), not group.Options[5] (Standard China).
	sel := &endpointCaptureSelector{
		fakeSelector: &fakeSelector{},
		homeIdx: []int{func() int {
			for i, r := range (&llmSetup{}).providerRows() {
				if r.group != nil && r.group.Label == "Z.AI" {
					return i
				}
			}
			return -1
		}()},
		epAnswer:   5,
		epAnswerOK: true,
	}
	setup := newLLMSetup(setupTestConfig(t, sel))
	defer setup.closeState()
	ok, err := setup.pickProvider()
	if err != nil || !ok {
		t.Fatalf("pickProvider ok=%v err=%v", ok, err)
	}
	if sel.epLabel != "Z.AI" || sel.epCalls != 1 || len(sel.epItems) != 6 {
		t.Fatalf("endpoint page calls = %d label = %q items = %d", sel.epCalls, sel.epLabel, len(sel.epItems))
	}
	if setup.choice.DefaultBaseURL != "https://open.bigmodel.cn/api/coding/paas/v4" || setup.endpointAPIPath() != appcfg.APIPathChatCompletions {
		t.Fatalf("picked choice = %s (%s), want Coding Plan China OpenAI endpoint", setup.choice.DefaultBaseURL, setup.endpointAPIPath())
	}
	// The home page rows did not gain protocol columns or URL descriptions.
	homeItems := setup.providerRows()
	for _, row := range homeItems {
		if row.group != nil && (row.item.Description != "" || row.item.Protocol != "") {
			t.Fatalf("home group row changed: %+v", row.item)
		}
	}

	// Reopening on a previous choice opens on its position in the reordered
	// list: choices[4] (China Anthropic) is group.Options[3] in the registry.
	setup.choice = choices[4]
	sel.homeIdx = append(sel.homeIdx, sel.homeIdx[0])
	sel.epAnswerOK = false
	_, err = setup.pickProvider()
	if err != nil {
		t.Fatalf("reopen pickProvider err = %v", err)
	}
	if sel.epDefault != 4 {
		t.Fatalf("reopen defaultIdx = %d, want 4 (position in ordered choices)", sel.epDefault)
	}
}

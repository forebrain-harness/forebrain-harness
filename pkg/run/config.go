// Provider client construction from agent config.
package run

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/anthropic"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/google"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/opencode"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"go.yaml.in/yaml/v3"
)

type LLMProviderYAML struct {
	// ID names the configured row this entry was projected from, so a reader
	// can ask what that row may do instead of what any row naming the same
	// provider/model does (owner 2026-11-10). Runtime-only.
	ID       string                  `yaml:"-" json:"-"`
	Provider string                  `yaml:"provider" json:"provider"`
	Model    string                  `yaml:"model" json:"model"`
	APIKey   string                  `yaml:"api_key,omitempty" json:"api_key,omitempty"`
	BaseURL  string                  `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	APIPath  string                  `yaml:"api_path,omitempty" json:"api_path,omitempty"`
	Params   appcfg.LLMRequestParams `yaml:"params,omitempty" json:"params,omitempty"`
	Models   appcfg.StringList       `yaml:"-" json:"-"`
	// MaxOutputTokens is the row's own output limit, 0 when it names none.
	// It is an exact value for this entry, so it wins over the catalog's
	// per-provider/model default. Runtime-only: a config file never sets it.
	MaxOutputTokens int64 `yaml:"-" json:"-"`
	// URLVerbatim (「自定义协议」) sends a custom model's request to BaseURL
	// exactly as stored instead of appending the protocol's path. APIPath
	// then only names the protocol. Runtime-only.
	URLVerbatim bool `yaml:"-" json:"-"`
}

type AgentConfigYAML struct {
	Description string             `yaml:"description" json:"description"`
	LLMChain    []*LLMProviderYAML `yaml:"-" json:"-"`
}

func (p *LLMProviderYAML) UnmarshalYAML(n *yaml.Node) error {
	var w struct {
		Provider string                  `yaml:"provider"`
		Model    appcfg.StringList       `yaml:"model"`
		APIKey   string                  `yaml:"api_key"`
		BaseURL  string                  `yaml:"base_url"`
		APIPath  string                  `yaml:"api_path"`
		Params   appcfg.LLMRequestParams `yaml:"params,omitempty"`
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "model" {
			if err := w.Model.UnmarshalYAMLNode(n.Content[i+1]); err != nil {
				return err
			}
			continue
		}
		switch n.Content[i].Value {
		case "provider":
			if err := n.Content[i+1].Decode(&w.Provider); err != nil {
				return err
			}
		case "api_key":
			if err := n.Content[i+1].Decode(&w.APIKey); err != nil {
				return err
			}
		case "base_url":
			if err := n.Content[i+1].Decode(&w.BaseURL); err != nil {
				return err
			}
		case "api_path":
			if err := n.Content[i+1].Decode(&w.APIPath); err != nil {
				return err
			}
		case "params":
			if err := n.Content[i+1].Decode(&w.Params); err != nil {
				return err
			}
		}
	}
	*p = LLMProviderYAML{
		Provider: w.Provider,
		Model:    w.Model.First(),
		APIKey:   w.APIKey,
		BaseURL:  w.BaseURL,
		APIPath:  w.APIPath,
		Models:   append(appcfg.StringList(nil), w.Model...),
	}
	if len(w.Params) > 0 {
		p.Params = append(appcfg.LLMRequestParams(nil), w.Params...)
	}
	return nil
}

// LoadAgentConfigsFromRoot builds one entry per agent definition from the
// install-wide model table (resolvedAgentProviders): every agent reads the same
// rows, and an empty table is an agent with no model to run on until the user
// configures one with /connect.
func LoadAgentConfigsFromRoot(cfg *appcfg.Root) (map[string]AgentConfigYAML, error) {
	if cfg == nil || len(cfg.Agents.Definitions) == 0 {
		return nil, fmt.Errorf("no agent definitions in config")
	}
	result := make(map[string]AgentConfigYAML, len(cfg.Agents.Definitions))
	for name := range cfg.Agents.Definitions {
		entry := AgentConfigYAML{}
		chain := llmYAMLsFromResolved(resolvedAgentProviders(cfg, name))
		if len(chain) > 0 {
			entry.LLMChain = chain
		}
		result[name] = entry
	}
	return result, nil
}

// modelSelector picks one entry out of an agent's configured provider chain.
// The zero value picks the chain's primary entry; naming a model picks that
// model wherever it sits in the chain; naming both halves requires the pair to
// match, which is what a user's explicit choice deserves; naming an id picks
// the configured row that id is, and nothing else — the same provider/model
// may be configured several times (another base url, api path or key), and an
// id that names no row is a failure, never a quiet fall-back to a twin.
type modelSelector struct {
	id       string
	provider string
	model    string
}

// errModelNotConfigured is the one answer every resolution failure gives:
// the requested model is not something this session holds credentials for.
// Callers that treat an absent model as "feature disabled" rather than as an
// error say so at their own call site.
var errModelNotConfigured = errors.New("model is not configured for this agent")

// errLLMKeyMissing is "this model has no key", recognized by the run's entry
// point so the failure can say where a key is entered. The sentence a person
// reads is unchanged: "llm api_key is required for provider <x>".
var errLLMKeyMissing = errors.New("llm api_key is required")

// resolveAgentProvider finds the provider-chain entry a selector names.
//
// Matching by model alone also accepts a chain entry that shares the model's
// provider but names a different model — that is how a mid-session model switch
// reaches a client for a model the chain does not list verbatim; the catalog
// supplies the provider. Both halves given is an exact-pair match with no such
// widening.
func resolveAgentProvider(cfg *appcfg.Root, agentType string, sel modelSelector) (appcfg.AgentLLMProviderConfig, error) {
	if cfg == nil {
		return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
	}
	providers := resolvedAgentProviders(cfg, agentType)
	if len(providers) == 0 {
		return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
	}
	// A named row id is the whole selection: the user picked that row, so a
	// missing row is an error rather than another row of the same pair.
	if wantID := strings.TrimSpace(sel.id); wantID != "" {
		for _, provider := range providers {
			if strings.TrimSpace(provider.ID) == wantID {
				return provider, nil
			}
		}
		return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
	}
	wantProvider := strings.TrimSpace(sel.provider)
	wantModel := strings.TrimSpace(sel.model)
	if wantModel == "" {
		if wantProvider != "" {
			return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
		}
		// An empty selection is the default model: default_model when the
		// agent's definition names one, otherwise the first entry. A dangling
		// default_model is an error, never a quiet fall-back to the first
		// entry — the loader refuses one, but a hot-edited config can still
		// carry it.
		return effectiveDefaultProvider(cfg, agentType)
	}
	for _, provider := range providers {
		if !strings.EqualFold(strings.TrimSpace(provider.Model), wantModel) {
			continue
		}
		if wantProvider != "" && !strings.EqualFold(strings.TrimSpace(provider.Provider), wantProvider) {
			continue
		}
		return provider, nil
	}
	if wantProvider != "" {
		return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
	}
	providerName := ProviderForAgentModel(cfg, agentType, wantModel)
	if providerName == "" {
		return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
	}
	for _, provider := range providers {
		if !strings.EqualFold(strings.TrimSpace(provider.Provider), providerName) {
			continue
		}
		provider.Model = wantModel
		return provider, nil
	}
	return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
}

// resolveAgentLLM builds the client for the entry a selector names.
func resolveAgentLLM(cfg *appcfg.Root, agentType string, sel modelSelector) (appcfg.AgentLLMProviderConfig, llm.LLM, error) {
	provider, err := resolveAgentProvider(cfg, agentType, sel)
	if err != nil {
		return appcfg.AgentLLMProviderConfig{}, nil, err
	}
	chain := llmYAMLsFromResolved([]appcfg.AgentLLMProviderConfig{provider})
	if len(chain) == 0 || chain[0] == nil {
		return provider, nil, errModelNotConfigured
	}
	client, err := NewLLMFromYAML(chain[0])
	if err != nil {
		return provider, nil, err
	}
	return provider, client, nil
}

// NewLLMForAgentType builds the client for an agent's primary model, resolving
// agents.definitions[agentType] and falling back to the main agent's providers.
//
// It returns (nil, nil) when nothing resolves: its callers are auxiliary model
// users (the goal evaluator, context compaction) that
// treat an unconfigured model as "this feature is off" rather than as a failure.
func NewLLMForAgentType(cfg *appcfg.Root, agentType string) (llm.LLM, error) {
	_, client, err := resolveAgentLLM(cfg, agentType, modelSelector{})
	if errors.Is(err, errModelNotConfigured) {
		return nil, nil
	}
	return client, err
}

// NewLLMForAgentModel builds the configured client for a specific model in an
// agent's provider chain, and reports which provider serves it. Used when a
// model switch requires pre-turn compaction with the previous model, which is
// likewise skipped rather than failed when the model is gone: ("", nil, nil).
func NewLLMForAgentModel(cfg *appcfg.Root, agentType, model string) (string, llm.LLM, error) {
	provider, client, err := resolveAgentLLM(cfg, agentType, modelSelector{model: model})
	if errors.Is(err, errModelNotConfigured) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(provider.Provider), client, nil
}

// ProviderForAgentModel names the provider that serves a model for this agent:
// the chain entry that lists it, or — when the chain does not list it verbatim —
// the catalog's unambiguous provider for that model id, provided the agent has
// that provider configured. Empty when neither answers.
func ProviderForAgentModel(cfg *appcfg.Root, agentType, model string) string {
	model = strings.TrimSpace(model)
	if cfg == nil || model == "" {
		return ""
	}
	for _, provider := range resolvedAgentProviders(cfg, agentType) {
		if strings.EqualFold(strings.TrimSpace(provider.Model), model) {
			return strings.TrimSpace(provider.Provider)
		}
	}
	matchedProvider := ""
	for _, candidate := range llm.AllModels() {
		if !strings.EqualFold(strings.TrimSpace(candidate.APIModel), model) {
			continue
		}
		// The login-backed providers' catalog rows are reference data: their
		// real model sets come from the account. Counting them here would make
		// every shared id (glm-5.3, kimi-k3, gpt-5.5 …) ambiguous and answer
		// nothing, where the static row's provider answers today.
		if llm.LoginBackedProvider(candidate.Provider) {
			continue
		}
		if matchedProvider != "" && !strings.EqualFold(matchedProvider, candidate.Provider) {
			return ""
		}
		matchedProvider = strings.TrimSpace(candidate.Provider)
	}
	if matchedProvider == "" {
		return ""
	}
	for _, provider := range resolvedAgentProviders(cfg, agentType) {
		if strings.EqualFold(strings.TrimSpace(provider.Provider), matchedProvider) {
			return matchedProvider
		}
	}
	return ""
}

// resolvedAgentProviders returns every configured model; agentType no longer
// narrows the list (owner 2026-11-07: one install-wide table), so every agent
// — the primary one and each typed subagent — reads the same view.
func resolvedAgentProviders(cfg *appcfg.Root, agentType string) []appcfg.AgentLLMProviderConfig {
	return appcfg.ConfiguredLLMs(cfg)
}

// effectiveDefaultProvider resolves the entry an empty model selection uses:
// the answer the install-wide view gives for this agent
// (appcfg.EffectiveDefaultLLMFor — its own choice, then main's, then the first
// configured row). A reference the view cannot resolve is skipped inside the
// view, so a deleted row cannot stop a run; with nothing configured at all the
// answer is errModelNotConfigured, which callers read as "this feature is off".
func effectiveDefaultProvider(cfg *appcfg.Root, agentType string) (appcfg.AgentLLMProviderConfig, error) {
	if entry := appcfg.EffectiveDefaultLLMFor(cfg, agentType); entry != nil {
		return *entry, nil
	}
	return appcfg.AgentLLMProviderConfig{}, errModelNotConfigured
}

func llmYAMLsFromResolved(cfgs []appcfg.AgentLLMProviderConfig) []*LLMProviderYAML {
	if len(cfgs) == 0 {
		return nil
	}
	out := make([]*LLMProviderYAML, len(cfgs))
	for i := range cfgs {
		c := cfgs[i]
		out[i] = &LLMProviderYAML{
			ID:              c.ID,
			Provider:        c.Provider,
			Model:           c.Model,
			APIKey:          c.APIKey,
			BaseURL:         c.BaseURL,
			APIPath:         c.APIPath,
			Params:          append(appcfg.LLMRequestParams(nil), c.Params...),
			MaxOutputTokens: c.MaxOutputTokens,
			URLVerbatim:     c.URLVerbatim,
		}
	}
	return out
}

func NewLLMFromYAML(cfg *LLMProviderYAML) (llm.LLM, error) {
	if cfg == nil {
		return nil, fmt.Errorf("nil llm provider")
	}
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	model := strings.TrimSpace(cfg.Model)
	// The row's key and endpoint are the values the model table holds: no
	// environment variable supplies a model's key any more (owner 2026-11-07,
	// plans 262 and 268), so a row is used exactly as it was stored.
	apiKey := strings.TrimSpace(cfg.APIKey)
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if prov == "" {
		return nil, fmt.Errorf("llm provider is required")
	}
	if model == "" {
		return nil, fmt.Errorf("llm model is required for provider %s", prov)
	}
	apiPath := strings.TrimSpace(cfg.APIPath)
	// A user-defined model names its protocol (the custom form requires
	// one): nothing here infers it from a catalog that does not know the
	// model.
	if prov == appcfg.CustomProvider && apiPath == "" {
		return nil, fmt.Errorf("a custom model needs an API protocol")
	}
	// The custom protocol speaks Chat Completions to one exact URL. Anything
	// else naming it — another provider, or a different protocol — is refused
	// by the write path; a configuration that reached here anyway is refused
	// too rather than quietly sent somewhere else.
	if cfg.URLVerbatim && (prov != appcfg.CustomProvider || apiPath != appcfg.APIPathChatCompletions) {
		return nil, errCustomProtocolMisuse
	}
	if prov == "chatgpt" {
		home, err := home.Root()
		if err != nil {
			return nil, err
		}
		// credentials.chatgpt in forebrain.yaml wins; otherwise <FOREBRAIN_HOME>/auth.json.
		authPath := openai.CredentialsPath(home)
		if _, err := openai.Load(authPath); err != nil {
			return nil, fmt.Errorf("ChatGPT login required; put a Codex auth.json at %s (or set credentials.chatgpt in forebrain.yaml), or run /connect: %w", authPath, err)
		}
		maxTokens := llm.OutputTokenCap("openai", model, cfg.MaxOutputTokens)
		transport := &openai.Transport{Path: authPath}
		return wrapUsageAccountingLLM(openai.NewResponsesLLMWithWebSearch(
			"oauth", openai.CodexBaseURL, model, maxTokens, cfg.Params.Bytes(), "live", transport,
		)), nil
	}
	if prov == "opencode" || prov == "opencode-go" {
		return newOpenCodeLLM(prov, model, apiKey, baseURL, cfg)
	}
	if _, _, ok := minimax.ParseProvider(prov); ok {
		return newMiniMaxLLM(prov, model, baseURL, cfg)
	}
	// A provider a local subscription plugin registered a factory for builds
	// its own client: the login is the credential, and the factory owns the
	// endpoint and the request shape, so the key and URL checks below do not
	// apply to it.
	if client, ok, err := llm.BuildProviderLLM(llm.ProviderLLMRequest{
		Provider:        prov,
		Model:           model,
		APIKey:          apiKey,
		BaseURL:         baseURL,
		APIPath:         apiPath,
		MaxOutputTokens: llm.OutputTokenCap(prov, model, cfg.MaxOutputTokens),
		ParamsJSON:      cfg.Params.Bytes(),
	}); ok {
		if err != nil {
			return nil, err
		}
		return wrapUsageAccountingLLM(client), nil
	}
	if apiKey == "" {
		// Same sentence as before, wrapped around a sentinel so the run's entry
		// point can add where a key comes from (Settings › Models) without the
		// constructor knowing about pages.
		return nil, fmt.Errorf("%w for provider %s", errLLMKeyMissing, prov)
	}
	if baseURL == "" {
		return nil, fmt.Errorf("llm base_url is required for provider %s", prov)
	}
	maxTokens := llm.OutputTokenCap(prov, model, cfg.MaxOutputTokens)
	// Which client a row speaks is one decision (opencode.ClientProtocol), the
	// same one the thinking-level list is trimmed by: a level a picker offers is
	// therefore a level this client can send. The path names the protocol, and
	// the client it picks appends its own endpoint to the base URL — so
	// "/v1/messages" here selects the Anthropic Messages client rather than a URL
	// anything is sent to, exactly as "/responses" selects the Responses client.
	// A provider whose endpoint serves Messages under its own name (a proxy, or a
	// mirror of a Claude service) reaches it this way; anthropic and minimax
	// speak it without being told.
	switch opencode.ClientProtocol(prov, model, apiPath) {
	case opencode.ProtocolAnthropic:
		return wrapUsageAccountingLLM(anthropic.NewAgentLLM(apiKey, baseURL, model, int64(maxTokens), requestReasoningEffort(cfg.Params))), nil
	case opencode.ProtocolResponses:
		return wrapUsageAccountingLLM(openai.NewResponsesLLMWithCache(apiKey, baseURL, model, maxTokens, cfg.Params.Bytes(), openAIPromptCaching(prov))), nil
	}
	if cfg.URLVerbatim {
		// 「自定义协议」: the request goes to base_url exactly as the user
		// wrote it, Chat Completions shape, no path appended.
		target, err := url.Parse(baseURL)
		if err != nil || target.Host == "" {
			return nil, fmt.Errorf("llm base_url is not a request URL: %s", baseURL)
		}
		return wrapUsageAccountingLLM(openai.NewCompatLLMWithTransport(
			apiKey,
			baseURL,
			model,
			0,
			maxTokens,
			"",
			cfg.Params.Bytes(),
			&llm.ExactURLRoundTripper{Target: target},
		)), nil
	}
	return wrapUsageAccountingLLM(openai.NewCompatLLMWithPromptCaching(
		apiKey,
		baseURL,
		model,
		0,
		maxTokens,
		cfg.APIPath,
		cfg.Params.Bytes(),
		// Same gate as the /responses path above. Spelling it out here
		// again would leave this call site outside the reach of
		// TestOpenAIPromptCachingOnlyTargetsOpenAI, which is the test that
		// keeps prompt_cache_key from being sent to third-party endpoints
		// that never asked for it.
		openAIPromptCaching(prov),
	)), nil
}

// errCustomProtocolMisuse refuses the custom protocol anywhere but on a custom
// model speaking Chat Completions. It is one error because it is one rule, and
// the sentence is what a surface shows.
var errCustomProtocolMisuse = errors.New("custom protocol is only for custom models")

func openAIPromptCaching(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), "openai")
}

// openCodePlaceholderKey is the key handed to a client whose real credential
// is injected by the transport instead. Anthropic's endpoint accepts both
// x-api-key and Authorization: Bearer and the gateway judges by the bearer, so
// the placeholder never decides anything; the ChatGPT path already works this
// way with "oauth".
const openCodePlaceholderKey = "oauth-forebrain"

// openCodeAuthTransport adapts *opencode.Transport to the transport-injecting
// client constructors, which look for a SetBase method to wire their own
// wrapper chain (streaming frame filter, content-type fixer, usage accounting)
// into the transport they are handed. opencode.Transport carries a Base field
// but no setter — pkg/llm/opencode must not import this layer's interface — so
// the adapter supplies it here.
type openCodeAuthTransport struct {
	inner *opencode.Transport
}

func (t *openCodeAuthTransport) SetBase(base http.RoundTripper) {
	if t != nil && t.inner != nil {
		t.inner.Base = base
	}
}

func (t *openCodeAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.inner.RoundTrip(req)
}

// OwnsUserAgent forwards the inner transport's claim. The responses client
// blanks the User-Agent by default, because the ChatGPT/Codex backend expects
// none; OpenCode's Go subscription works the other way round, admitting a
// third-party client by the agent it announces. Without this forwarding the
// claim would stop at the adapter and the opencode responses family would
// reach the gateway anonymous.
func (t *openCodeAuthTransport) OwnsUserAgent() bool {
	return t != nil && t.inner != nil && t.inner.OwnsUserAgent()
}

// newOpenCodeLLM builds a client for one of the OpenCode surfaces.
//
// The credential is resolved in the order the login flows write it: an
// api_key in configuration (plaintext in the stored section, or an ${ENV}
// reference), then OPENCODE_API_KEY, then the stored login — the database row
// the composition root installs, with opencode.json as the file fallback —
// that /connect and the web login write. There is no anonymous fallback:
// every model, the free ones included, needs a login with a Go or Go Plus
// subscription or a Console key.
//
// The model decides the wire protocol, and the protocol decides which client
// the request goes to; each client gets the base URL whose path suffix it
// appends to. Because two models speak different protocols on the two
// surfaces, the provider is part of that decision too.
func newOpenCodeLLM(prov, model, apiKey, baseURL string, cfg *LLMProviderYAML) (llm.LLM, error) {
	// pkg/llm is Layer 0 and cannot read pkg/home, so the version the
	// User-Agent announces is installed here, at the composition root that
	// already knows it. OpenCode's Go subscription admits third-party clients
	// by that User-Agent.
	opencode.SetClientVersion(home.Version)

	goSubscription := strings.EqualFold(prov, "opencode-go")

	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv(opencode.APIKeyEnv))
	}
	auth := &opencode.Transport{}
	if key == "" {
		if homeRoot, err := home.Root(); err == nil {
			path := opencode.DefaultPath(homeRoot)
			// The presence check reads the stored login — the database row
			// once the composition root installed the store (plan 188 W13),
			// the file otherwise — exactly like the transport that follows.
			if _, err := opencode.LoadProcessCredentials(context.Background(), path); err == nil {
				auth.Path = path
			}
		}
	}
	if auth.Path == "" && key == "" {
		return nil, fmt.Errorf("OpenCode login or %s is required for provider %s; run /connect", opencode.APIKeyEnv, prov)
	}
	if auth.Path == "" {
		auth = opencode.NewKeyTransport(key)
	}
	// Requests the clients below do not wrap any other way still carry the
	// installed HTTP wrapper, the same chain every other provider runs through.
	if auth.Base == nil {
		auth.Base = llm.WrapHTTPTransport(nil)
	}

	protocol, err := opencode.ProtocolFor(prov, model)
	if err != nil {
		return nil, err
	}
	inferenceRoot := strings.TrimSpace(baseURL)
	if inferenceRoot == "" {
		inferenceRoot = opencode.ProviderBaseURL(prov)
	}
	clientBase := opencode.ClientBaseURL(protocol, goSubscription, inferenceRoot)
	// The cap comes from the same resolver every other provider uses. The old
	// note here said OpenCode's table carried windows but no output limits;
	// that stopped being true once the shipped catalog (assets/models.json,
	// refreshed with each build) carried limit.output for these ids.
	maxTokens := llm.OutputTokenCap(prov, model, cfg.MaxOutputTokens)
	transport := &openCodeAuthTransport{inner: auth}

	switch protocol {
	case opencode.ProtocolResponses:
		return wrapUsageAccountingLLM(openai.NewResponsesLLMWithWebSearchCache(
			openCodePlaceholderKey, clientBase, model, maxTokens, cfg.Params.Bytes(), "", transport, false,
		)), nil
	case opencode.ProtocolAnthropic:
		return wrapUsageAccountingLLM(anthropic.NewAgentLLMWithTransport(
			openCodePlaceholderKey, clientBase, model, int64(maxTokens), transport, requestReasoningEffort(cfg.Params),
		)), nil
	case opencode.ProtocolGoogle:
		return wrapUsageAccountingLLM(google.NewAgentLLM(
			openCodePlaceholderKey, clientBase, model, int64(maxTokens), transport,
		)), nil
	default:
		return wrapUsageAccountingLLM(openai.NewCompatLLMWithTransport(
			openCodePlaceholderKey, clientBase, model, 0, maxTokens, "", cfg.Params.Bytes(), transport,
		)), nil
	}
}

// newMiniMaxLLM builds the client for one MiniMax M plan sign-in.
//
// The login is the credential: a row's api_key is never read — an M plan row
// holds none — and a missing login is refused with the sentence /connect
// answers. Both grants speak Anthropic Messages, so one client serves all four
// rows; what differs is the transcription the transport stamps (the agent
// identity, or just the CLI grant's own User-Agent), which is what the plan
// bills through.
func newMiniMaxLLM(prov, model, baseURL string, cfg *LLMProviderYAML) (llm.LLM, error) {
	ident, region, ok := minimax.ParseProvider(prov)
	if !ok {
		return nil, fmt.Errorf("unknown MiniMax provider %s", prov)
	}
	// pkg/llm is Layer 0 and cannot read pkg/home, so the version the login
	// grant's User-Agent names is installed here, at the composition root.
	minimax.SetClientVersion(home.Version)
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	client, err := minimax.NewClient(prov, root)
	if err != nil {
		return nil, err
	}
	// The presence check reads the stored login — the database row once the
	// composition root installed the store, the file otherwise — exactly like
	// the transport that follows.
	if _, err := client.Load(context.Background()); err != nil {
		if errors.Is(err, minimax.ErrNoLogin) {
			return nil, fmt.Errorf("MiniMax M plan login required for provider %s; run /connect", prov)
		}
		return nil, fmt.Errorf("MiniMax M plan login for provider %s is unreadable; run /connect again: %w", prov, err)
	}
	inference := strings.TrimSpace(baseURL)
	if inference == "" {
		inference = minimax.InferenceBase(ident, region)
	}
	auth := &minimax.Transport{Provider: prov, Home: root}
	// Requests carry the installed HTTP wrapper, the same chain every other
	// provider runs through.
	auth.Base = llm.WrapHTTPTransport(nil)
	maxTokens := llm.OutputTokenCap(prov, model, cfg.MaxOutputTokens)
	return wrapUsageAccountingLLM(anthropic.NewAgentLLMWithTransport(
		minimax.PlaceholderAPIKey, inference, model, int64(maxTokens), auth,
		requestReasoningEffort(cfg.Params),
	)), nil
}

func requestReasoningEffort(params appcfg.LLMRequestParams) string {
	if len(params) == 0 {
		return ""
	}
	var values map[string]any
	if json.Unmarshal(params.Bytes(), &values) != nil {
		return ""
	}
	reasoning, _ := values["reasoning"].(map[string]any)
	effort, _ := reasoning["effort"].(string)
	return strings.TrimSpace(effort)
}

const planModeFullReminderEveryNTurns = 5

const planModeTurnsBetweenReminders = 5

// reminderRunCacheCap bounds a reminder anchor's per-run cache to prevent
// unbounded growth across long-lived agent sessions.
const reminderRunCacheCap = 512

// reminderRunAnchor pins each run's injected reminder to the exact history
// boundary where it first entered the model's context.
//
// Within one tool-orchestrated run the wrapper's Execute is invoked once per
// LLM iteration. The reminder must sit at the same index in every request, and
// the history before that index must be byte-identical, so the provider keeps
// its cached prefix and only the appended tail is re-sent. The anchor caches
// the reminder text first sent in a run together with the length and hash of
// the history it was appended to; later iterations re-insert at that boundary
// instead of re-deriving a position. Plan mode owns the reminder that needs
// this guarantee today.
type reminderRunAnchor struct {
	mu       sync.Mutex
	runCache map[string]reminderAnchorEntry
	order    []string
}

// reminderAnchorEntry is one run's pinned reminder and its history boundary.
type reminderAnchorEntry struct {
	reminder   string
	anchorLen  int
	anchorHash [sha256.Size]byte
	anchored   bool
}

func newReminderRunAnchor() *reminderRunAnchor {
	return &reminderRunAnchor{runCache: make(map[string]reminderAnchorEntry)}
}

// anchor returns the reminder text first sent in this run and the boundary
// where it was first appended. Together they guarantee that every later tool
// iteration sends the previous request history as an exact prefix and only
// appends new assistant/tool/user messages. Rebuilding the text is not safe:
// dynamic details such as planExists can change after a write tool executes.
func (a *reminderRunAnchor) anchor(runID string, msgs []llm.Message, candidate string) (string, int) {
	if runID == "" {
		return candidate, len(msgs)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if entry, ok := a.runCache[runID]; ok && entry.anchored {
		if entry.anchorLen <= len(msgs) && planMessagePrefixHash(msgs[:entry.anchorLen]) == entry.anchorHash {
			return entry.reminder, entry.anchorLen
		}
		// The prefix can only legitimately disappear when the live context was
		// replaced (for example by an explicit compaction checkpoint). Caching
		// across that replacement is impossible, so establish a new append-only
		// boundary for the replacement history.
		entry.reminder = candidate
		entry.anchorLen = len(msgs)
		entry.anchorHash = planMessagePrefixHash(msgs)
		a.runCache[runID] = entry
		return entry.reminder, entry.anchorLen
	}

	entry := a.runCache[runID]
	entry.reminder = candidate
	entry.anchorLen = len(msgs)
	entry.anchorHash = planMessagePrefixHash(msgs)
	entry.anchored = true
	a.runCache[runID] = entry
	a.order = append(a.order, runID)
	if len(a.order) > reminderRunCacheCap {
		oldest := a.order[0]
		a.order = a.order[1:]
		delete(a.runCache, oldest)
	}
	return entry.reminder, entry.anchorLen
}

type planModeLLM struct {
	inner llm.LLM
	// stateRoot is the per-agent state root (a workspace root) onto which the
	// mode/plan stores join "state". It must match the root every other
	// per-agent seam resolves for this agent, or the plan path the model is
	// told to edit won't match the path GuardWrite allows.
	stateRoot  string
	projectKey string
	// office marks a runtime of an office conversation: exit_plan_mode is
	// offered only while the user has the conversation in plan mode, and the
	// plan-mode reminders are worded for office work.
	office bool
	// anchor keeps the injected reminder at an immutable history boundary for
	// the life of a run. The kind is derived from transcript-visible msgs; the
	// completed text is cached because dynamic details such as planExists can
	// change after a write tool executes.
	anchor *reminderRunAnchor
}

func wrapPlanModeLLM(inner llm.LLM, stateRoot string, projectKeys ...string) llm.LLM {
	if inner == nil {
		return nil
	}
	projectKey := ""
	if len(projectKeys) > 0 {
		projectKey = strings.TrimSpace(projectKeys[0])
	}
	return &planModeLLM{
		inner:      inner,
		stateRoot:  strings.TrimSpace(stateRoot),
		projectKey: strings.TrimSpace(projectKey),
		anchor:     newReminderRunAnchor(),
	}
}

// wrapPlanModeLLMFor is wrapPlanModeLLM for a runtime of a given project
// type. An office runtime offers exit_plan_mode only while the user has the
// conversation in plan mode, and words its reminders for office work.
func wrapPlanModeLLMFor(inner llm.LLM, stateRoot, projectKey, projectType string) llm.LLM {
	w, ok := wrapPlanModeLLM(inner, stateRoot, projectKey).(*planModeLLM)
	if !ok {
		return nil
	}
	w.office = projectType == state.ProjectTypeOffice
	return w
}

// withoutTool returns a new slice with the named tool removed. The caller's
// slice is never modified.
func withoutTool(tools []*llm.Tool, name string) []*llm.Tool {
	out := make([]*llm.Tool, 0, len(tools))
	for _, t := range tools {
		if t == nil || t.Name() != name {
			out = append(out, t)
		}
	}
	return out
}

func (w *planModeLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	// An explicitly invoked skill is the user's own choice of workflow for this
	// turn, so the sign-off plan mode exists to obtain has already been given.
	// Offering it here costs an approval round-trip: plan mode would confine
	// the skill's writes to the plan directory (WithAllowedPlanPath below) and
	// route its deliverable through exit_plan_mode. The gate is per-request and
	// the activation lives on this turn alone, so the next turn offers the tool
	// again, and the user who does want plan mode still has the hotkey and
	// /plan. Subagents never inherit it: withoutExplicitSkills clears the
	// activation before dispatch.
	if _, ok := explicitSkillActivationFromContext(ctx); ok {
		tools = withoutTool(tools, "enter_plan_mode")
	}
	if w.stateRoot == "" {
		// Office hides exit_plan_mode unless plan mode is proven; every early
		// exit below fails closed the same way.
		if w.office {
			tools = withoutTool(tools, "exit_plan_mode")
		}
		return w.inner.Execute(ctx, msgs, tools)
	}
	sid := llm.AgentSessionIDFromContext(ctx)
	if sid == "" {
		if w.office {
			tools = withoutTool(tools, "exit_plan_mode")
		}
		return w.inner.Execute(ctx, msgs, tools)
	}
	st, err := state.Get(w.stateRoot, sid)
	if err != nil {
		if w.office {
			tools = withoutTool(tools, "exit_plan_mode")
		}
		return w.inner.Execute(ctx, msgs, tools)
	}
	// The user puts an office conversation into plan mode explicitly, so the
	// tool is offered only once that state has been read and says plan.
	if w.office && st.Mode != state.ModePlan {
		tools = withoutTool(tools, "exit_plan_mode")
	}
	if st.Mode != state.ModePlan {
		return w.executeImplementationPhase(ctx, msgs, tools, st)
	}
	// The plan directory and the plan files that are THIS conversation's are
	// resolved together here: the directory is the project's shared plans/
	// directory, and the ownership record — never "the newest .md in it" —
	// decides what the current plan is. PlanSessionIDFromContext falls back to
	// the agent session id, so a worker inheriting plan mode resolves its parent
	// conversation's set and directory.
	planSID := tool.PlanSessionIDFromContext(ctx)
	projectRoot := tool.ProjectRootFromContext(ctx)
	planDir := state.PlanDir(projectRoot, w.stateRoot)
	planSet := state.PlanSetForSession(projectRoot, w.stateRoot, planSID)
	// The reminder names the most recently modified plan file the conversation
	// authored; the approval and display surfaces read the whole set.
	planFile := planSet.CurrentPath()
	planExists := strings.TrimSpace(planSet.Document()) != ""
	// Stateless throttle + kind, derived from the transcript-visible msgs.
	// PlanTurnCount is deprecated for this decision: counting IsMeta
	// plan-reminders and human turns directly from the message slice avoids
	// drift after compaction and makes the accounting resume-safe (directions
	// 1 + 2). The persisted reminders are read back from the transcript by
	// transcriptSession.build, so they appear here as IsMeta user messages.
	reminderCount, turnsSinceReminder, exitExists := analyzePlanReminders(msgs)
	inject := reminderCount == 0 || turnsSinceReminder >= planModeTurnsBetweenReminders
	ctx = tool.WithAllowedPlanPath(ctx, planDir)
	if !inject {
		// Throttled: a recent persisted reminder (read back from the
		// transcript) already provides plan context. AllowedPlanPath is still
		// wired so GuardWrite keeps enforcing the plan-only write policy.
		return w.inner.Execute(ctx, msgs, tools)
	}
	kind := planModeKindForCount(reminderCount)
	isReentry := exitExists && reminderCount == 0
	// Any child gets the subagent variant: a typed worker that inherits plan
	// mode (one that can write files, e.g. general-purpose) is no more able to
	// end the parent's planning phase than a fork child is, so it must not be
	// told to call exit_plan_mode — doing so would only flip its own worker
	// state.
	isSubagent := tool.IsForkChildFromContext(ctx) || strings.TrimSpace(tool.SubagentTypeFromContext(ctx)) != ""
	reminder := buildPlanModeReminder(planDir, planFile, planExists, kind, isReentry, isSubagent)
	if w.office {
		reminder = buildOfficePlanModeReminder(planDir, planFile, planExists, kind, isReentry, isSubagent)
	}
	reminder = appendPlanSetGuidance(reminder, kind, isSubagent, planSet)
	reminder, insertAt := w.stableReminderForRun(ctx, msgs, reminder)
	msgs = injectAndRecordPlanReminder(ctx, msgs, reminder, insertAt)
	return w.inner.Execute(ctx, msgs, tools)
}

// injectAndRecordPlanReminder puts the reminder into the request and publishes
// it to the enclosing orchestration loop, which adopts it into the live session
// so it is persisted in the position the model saw it.
func injectAndRecordPlanReminder(ctx context.Context, msgs []llm.Message, reminder string, insertAt int) []llm.Message {
	if strings.TrimSpace(reminder) == "" {
		return msgs
	}
	insertAt = clampPlanReminderIndex(msgs, insertAt)
	reminderMessage := planReminderMessage(reminder)
	// The anchor may already hold this exact reminder, because the loop adopted
	// it into the live session on an earlier iteration while the throttle's
	// count restarted behind a fresh exit_plan_mode boundary. An anchor that is
	// already occupied by this reminder is this reminder: inserting a second
	// copy would send the model the same paragraph twice and break the
	// append-only prefix the anchor exists to preserve.
	if insertAt < len(msgs) && planReminderMessagesEqual(msgs[insertAt], reminderMessage) {
		return msgs
	}
	recordReminderAdoption(ctx, reminderMessage, insertAt)
	return insertPlanReminderMessage(msgs, reminderMessage, insertAt)
}

func planReminderMessagesEqual(a, b llm.Message) bool {
	if a.Role != b.Role || a.IsMeta != b.IsMeta {
		return false
	}
	return llm.TextContent(a.Parts...) == llm.TextContent(b.Parts...)
}

// stableReminderForRun returns both the exact reminder text first sent in this
// run and the boundary where it was first appended. See reminderRunAnchor for
// why the pair guarantees an append-only history within a run.
func (w *planModeLLM) stableReminderForRun(ctx context.Context, msgs []llm.Message, candidate string) (string, int) {
	return w.anchor.anchor(strings.TrimSpace(tool.RunIDFromContext(ctx)), msgs, candidate)
}

func planMessagePrefixHash(msgs []llm.Message) [sha256.Size]byte {
	// Hash the complete serializable representation rather than a text-only
	// projection. If any provider-relevant message field before the reminder
	// changes, it must not be mistaken for the append-only history whose cache
	// entry we are preserving.
	raw, err := json.Marshal(msgs)
	if err != nil {
		return sha256.Sum256(nil)
	}
	return sha256.Sum256(raw)
}

// executeImplementationPhase handles the half of the plan loop that follows
// exit_plan_mode: the session is back in a working mode and is carrying out an
// approved plan. Without this the loop was open-ended - the agent implemented
// the plan and never returned to the file, so the plan on disk stayed a
// statement of intent with no record of what actually landed.
//
// The phase is derived, not stored: the session has exited plan mode, a plan
// file exists, and that file does not yet carry state.ImplementationHeading.
// Writing the implementation record is therefore what ends the reminders, which
// is precisely the loop closing.
func (w *planModeLLM) executeImplementationPhase(ctx context.Context, msgs []llm.Message, tools []*llm.Tool, st state.State) (*llm.Result, error) {
	planSID := tool.PlanSessionIDFromContext(ctx)
	projectRoot := tool.ProjectRootFromContext(ctx)
	planDir := state.PlanDir(projectRoot, w.stateRoot)
	// The plan directory stays writable outside plan mode: it is the path the
	// implementation record is written back into once the work is done.
	ctx = tool.WithAllowedPlanPath(ctx, planDir)
	// PlanKeptOnly: the user kept the plan as the deliverable and nothing
	// should nudge the model into carrying it out (always false for coding).
	if !st.HasExitedPlan || st.PlanKeptOnly {
		return w.inner.Execute(ctx, msgs, tools)
	}
	// A subagent must not close the parent's plan loop: it does not own the
	// plan, and its own session mode is a copy of the parent's.
	if tool.IsForkChildFromContext(ctx) || strings.TrimSpace(tool.SubagentTypeFromContext(ctx)) != "" {
		return w.inner.Execute(ctx, msgs, tools)
	}
	planSet := state.PlanSetForSession(projectRoot, w.stateRoot, planSID)
	var target string
	done, total := 0, 1
	if planSet.IsSet() {
		// A set advances one phase at a time: the next phase is the first one
		// the conversation authored that does not yet carry its record, and a
		// set whose every phase carries one has closed its loop.
		next, phasesDone := firstUnfinishedPlanPhase(planSet)
		if phasesDone == len(planSet.Phases) {
			return w.inner.Execute(ctx, msgs, tools)
		}
		target, done, total = next, phasesDone, len(planSet.Phases)
	} else {
		content := planSet.Document()
		if strings.TrimSpace(content) == "" || state.HasImplementationRecord(content) {
			return w.inner.Execute(ctx, msgs, tools)
		}
		target = planSet.CurrentPath()
	}
	reminderCount, turnsSinceReminder := analyzeImplementationReminders(msgs)
	if !(reminderCount == 0 || turnsSinceReminder >= planModeTurnsBetweenReminders) {
		return w.inner.Execute(ctx, msgs, tools)
	}
	// A handed-off plan reminds with the tech-lead contract instead: the
	// primary agent does not implement, it dispatches one executor subagent
	// on the chosen row and reviews its work (owner 2026-11-10). Coding and
	// office share it — the hand-off means the same thing in both.
	handedOff := st.PlanHandOff != nil && strings.TrimSpace(st.PlanHandOff.Model) != ""
	kind := planModeKindForCount(reminderCount)
	var reminder string
	switch {
	case planSet.IsSet() && handedOff:
		reminder = buildPlanSetHandOffReminder(planSet, *st.PlanHandOff, done, total, target, kind)
	case planSet.IsSet():
		reminder = buildPlanSetImplementationReminder(planSet, done, total, target, kind, w.office)
	case handedOff:
		reminder = buildPlanHandOffReminder(target, *st.PlanHandOff, kind)
	case w.office:
		reminder = buildOfficePlanImplementationReminder(target, kind)
	default:
		reminder = buildPlanImplementationReminder(target, kind)
	}
	reminder, insertAt := w.stableReminderForRun(ctx, msgs, reminder)
	msgs = injectAndRecordPlanReminder(ctx, msgs, reminder, insertAt)
	return w.inner.Execute(ctx, msgs, tools)
}

// planImplementationReminderMarker is the phrase every implementation reminder
// carries, so persisted reminders read back from the transcript can be counted
// the same stateless way plan-mode reminders are.
const planImplementationReminderMarker = "Plan follow-through required"

// analyzeImplementationReminders counts the implementation reminders already
// visible in the current implementation session - the messages after the last
// exit_plan_mode tool call - and the human turns since the most recent one.
func analyzeImplementationReminders(msgs []llm.Message) (reminderCount int, turnsSinceReminder int) {
	boundary := 0
	for i, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if strings.TrimSpace(tc.Function.Name) == "exit_plan_mode" {
				boundary = i + 1
			}
		}
	}
	lastReminderIdx := -1
	for i := boundary; i < len(msgs); i++ {
		if isImplementationReminderMessage(msgs[i]) {
			reminderCount++
			lastReminderIdx = i
		}
	}
	if lastReminderIdx < 0 {
		return reminderCount, 0
	}
	for i := lastReminderIdx + 1; i < len(msgs); i++ {
		if msgs[i].Role == llm.RoleUser && !msgs[i].IsMeta {
			turnsSinceReminder++
		}
	}
	return reminderCount, turnsSinceReminder
}

func isImplementationReminderMessage(m llm.Message) bool {
	if m.Role != llm.RoleUser || !m.IsMeta {
		return false
	}
	text := strings.ToLower(llm.TextContent(m.Parts...))
	return strings.Contains(text, strings.ToLower(planImplementationReminderMarker))
}

func buildPlanImplementationReminder(planFile, kind string) string {
	if kind == "sparse" {
		return fmt.Sprintf(
			"%s: before you report the work finished, update the plan file %s - tick off the completed tasks and append a '%s' section describing what actually landed.",
			planImplementationReminderMarker, planFile, state.ImplementationHeading,
		)
	}
	return planImplementationReminderMarker + " - read carefully.\n\n" + tool.ApprovedPlanExecutionPrompt(planFile)
}

// buildPlanHandOffReminder is buildPlanImplementationReminder for a plan the
// user handed to another model: the full form carries the whole tech-lead
// contract (the marker and heading it shares keep the reminder accounting
// untouched), the sparse one only the review-and-record core of it. A hand-off
// recorded as in place (plan 439) gets the in-place wording of both.
func buildPlanHandOffReminder(planFile string, h state.PlanHandOff, kind string) string {
	if kind == "sparse" {
		if h.InPlace {
			return fmt.Sprintf(
				"%s: before you report the work finished, review the executor's changes in the project directory yourself and append a '%s' section to the plan file %s with your verdict.",
				planImplementationReminderMarker, state.ImplementationHeading, planFile,
			)
		}
		return fmt.Sprintf(
			"%s: before you report the work finished, review the executor's worktree yourself and append a '%s' section to the plan file %s with your verdict.",
			planImplementationReminderMarker, state.ImplementationHeading, planFile,
		)
	}
	display := llm.FormatProviderModel(h.Provider, h.Model)
	ref := strings.TrimSpace(h.ModelID)
	return planImplementationReminderMarker + " - read carefully.\n\n" + tool.HandOffPlanExecutionPrompt(planFile, display, ref, h.Effort, h.InPlace)
}

// planSetContractSection is appended to the full plan-mode reminder (coding and
// office alike) when the main agent is planning: it is where the shared plans/
// directory, the NNN numbering, the README index and the plan-set contract are
// stated. The caller appends it rather than a format constant carrying it, so
// the four frozen office format constants and their golden file stay untouched.
const planSetContractSection = `
## Plans live in the project's plans/ directory

- Plan files are written to <project>/plans/, the same directory and structure the improve skill uses: NNN-<slug>.md files with monotonic numbering and a shared README.md index. The rest of the project is read-only in plan mode.
- Read plans/README.md and the existing NNN files first; continue numbering from the highest NNN + 1. Do not renumber or delete files you did not write.
- One focused change is one NNN-<slug>.md file. Multi-stage work is a set: one self-contained NNN-<slug>.md per phase (001-, 002-, ... in execution order), each following the same plan template as a single plan - drift check, Status, Why, current-state excerpts, commands, scope, ordered steps with verification, test plan, done criteria, STOP conditions, maintenance.
- Maintain README.md as the index: add a row per plan file with its title, dependencies and status (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED), in execution order. Only README.md links to the plan files; plan files refer to each other in plain text.
- Approval, review and execution cover the plan files this conversation wrote. The "current plan file" named above is the most recently modified file you authored; refine it or add phases - your set stays the plan under approval.`

// planSetSparseNoteFormat is the one line a sparse reminder adds while the
// conversation's episode is a set: the cadence-saving sparse text says nothing
// about phases, and a set that stayed silent about them would have the model
// treat its other phase files as somebody else's history.
const planSetSparseNoteFormat = " Plan set active: %d files you authored in plans/, execution order by NNN - approval covers your whole set."

// appendPlanSetGuidance adds the set guidance a subagent must not receive: a
// worker does not own the plan, so telling it about the set would only pay for
// text it cannot act on.
func appendPlanSetGuidance(reminder, kind string, isSubagent bool, planSet state.PlanSet) string {
	if isSubagent {
		return reminder
	}
	if kind != "sparse" {
		return reminder + planSetContractSection
	}
	if planSet.IsSet() {
		return reminder + fmt.Sprintf(planSetSparseNoteFormat, len(planSet.Phases))
	}
	return reminder
}

// planSetImplementationSparseFormat is the sparse follow-through reminder for a
// plan set: which phase is next, and how much of the set still owes its record.
const planSetImplementationSparseFormat = planImplementationReminderMarker +
	". Plan set: %d of %d phases carry their implementation record. Next phase: %s. Append the implementation record to it when its work is done."

// planSetOfficeImplementationSparseFormat is the office wording of the same
// reminder. It is its own name, aliasing the one template, because the four
// office format constants are deliberately frozen (their golden file is a
// prefix-stability guard) and office must not silently extend that frozen set.
const planSetOfficeImplementationSparseFormat = planSetImplementationSparseFormat

// planSetHandOffSparseFormat is the sparse follow-through reminder for a plan
// set the user handed to another model: the phase whose executor is next, and
// the verdict that closes it.
const planSetHandOffSparseFormat = planImplementationReminderMarker +
	". Plan set handed to %s: %d of %d phases carry their implementation record. Next phase: %s. Dispatch its executor, review, and record the verdict."

// buildPlanSetImplementationReminder is the follow-through reminder for a plan
// set the conversation executes itself. The full form carries the set contract,
// which closes over every phase; the sparse form names the next phase.
func buildPlanSetImplementationReminder(planSet state.PlanSet, done, total int, target, kind string, office bool) string {
	if kind == "sparse" {
		if office {
			return fmt.Sprintf(planSetOfficeImplementationSparseFormat, done, total, target)
		}
		return fmt.Sprintf(planSetImplementationSparseFormat, done, total, target)
	}
	return planImplementationReminderMarker + "\n\n" + tool.ApprovedPlanSetExecutionPrompt(planSet.EntryPath(), planSet.PhasePaths())
}

// buildPlanSetHandOffReminder is buildPlanSetImplementationReminder for a plan
// set handed to another model: the full form carries the tech-lead set contract.
func buildPlanSetHandOffReminder(planSet state.PlanSet, h state.PlanHandOff, done, total int, target, kind string) string {
	display := llm.FormatProviderModel(h.Provider, h.Model)
	if kind == "sparse" {
		return fmt.Sprintf(planSetHandOffSparseFormat, display, done, total, target)
	}
	ref := strings.TrimSpace(h.ModelID)
	return planImplementationReminderMarker + "\n\n" + tool.HandOffPlanSetExecutionPrompt(planSet.EntryPath(), planSet.PhasePaths(), display, ref, h.Effort, h.InPlace)
}

// firstUnfinishedPlanPhase reports the first phase of a set that does not carry
// its implementation record, and how many do. A phase file that a previous round
// already recorded is not asked for again.
func firstUnfinishedPlanPhase(planSet state.PlanSet) (string, int) {
	done := 0
	target := ""
	for _, phase := range planSet.Phases {
		if state.HasImplementationRecord(phase.Markdown) {
			done++
			continue
		}
		if target == "" {
			target = phase.Path
		}
	}
	if target == "" {
		target = planSet.EntryPath()
	}
	return target, done
}

// analyzePlanReminders inspects the LLM-bound message slice to derive the
// stateless plan-reminder accounting used by the throttle (direction 1) and
// the kind selection (direction 2). It is the replacement for the persisted
// PlanTurnCount, which could drift after compaction.
//
// The current "plan session" is scoped to the messages after the LAST
// exit_plan_mode tool call (an assistant message carrying a tool_call with
// Function.Name == "exit_plan_mode"). If no such call exists, the whole slice
// is the current state. This makes exit_plan_mode a counting boundary so
// that re-entering plan mode restarts the reminder cadence from zero.
//
// It returns:
//   - reminderCount: number of IsMeta plan-reminder user messages in the
//     current plan session (i.e. before the about-to-be-injected reminder).
//   - turnsSinceReminder: number of human turns (user, non-meta) after the
//     last plan-reminder in the current state. It is 0 when no reminder
//     exists in the session; the caller treats reminderCount==0 as "always
//     inject" regardless.
//   - exitExists: whether an exit_plan_mode tool call is present anywhere in
//     msgs, used to detect re-entry into plan mode.
func analyzePlanReminders(msgs []llm.Message) (reminderCount int, turnsSinceReminder int, exitExists bool) {
	// Boundary: index after the last exit_plan_mode assistant tool call.
	boundary := 0
	for i, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if strings.TrimSpace(tc.Function.Name) == "exit_plan_mode" {
				boundary = i + 1
				exitExists = true
			}
		}
	}
	lastReminderIdx := -1
	for i := boundary; i < len(msgs); i++ {
		if isPlanReminderMessage(msgs[i]) {
			reminderCount++
			lastReminderIdx = i
		}
	}
	if lastReminderIdx < 0 {
		return reminderCount, 0, exitExists
	}
	for i := lastReminderIdx + 1; i < len(msgs); i++ {
		if msgs[i].Role == llm.RoleUser && !msgs[i].IsMeta {
			turnsSinceReminder++
		}
	}
	return reminderCount, turnsSinceReminder, exitExists
}

// isPlanReminderMessage reports whether m is a persisted plan-mode reminder
// (an IsMeta user message whose text carries the plan-mode system-reminder).
func isPlanReminderMessage(m llm.Message) bool {
	if m.Role != llm.RoleUser || !m.IsMeta {
		return false
	}
	text := strings.ToLower(llm.TextContent(m.Parts...))
	return strings.Contains(text, "plan mode active")
}

// planModeKindForCount maps the number of already-injected reminders in the
// current plan session to the kind for the next injection. The 1st, 6th,
// 11th, ... reminder is "full".
func planModeKindForCount(count int) string {
	if count%planModeFullReminderEveryNTurns == 0 {
		return "full"
	}
	return "sparse"
}

func buildPlanModeReminder(planDir, planFile string, planExists bool, kind string, isReentry bool, isSubagent bool) string {
	// Fork-subagent variant: simplified reminder for child agents that inherit
	// plan mode from their parent. The subagent is confined to writing plan
	// files only and should use AskUserQuestion for clarification instead of
	// calling exit_plan_mode (which would only affect the child session).
	if isSubagent {
		if kind == "sparse" {
			return fmt.Sprintf(
				"Plan mode active (subagent). Write/edit plan files only inside %s (write_file creates the directory if it does not exist yet) - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. Use AskUserQuestion to clarify the approach.",
				planDir,
			)
		}
		return fmt.Sprintf(`PLAN MODE ACTIVE (subagent) - read carefully.

You are a subagent operating in plan mode. You MUST NOT make any edits to the codebase except to plan files inside this dedicated plan directory:

  %s

Files directly in this directory are the ONLY project files you should edit. The directory may not exist yet: write_file creates the directory on the first plan file. Every other project path stays unchanged by you; OS temp scratch ($TMPDIR, /tmp) is free for research output.

## Tool guidance in subagent plan mode

- read_file, code_search, references, definitions, list_directory, and shell (under the subagent's sandbox profile): free use
- user_interaction (AskUserQuestion): free use to clarify the approach
- write_file, edit_file: no hard gate in plan mode. Write only plan files inside the plan directory above and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself.
- shell is NOT gated by plan mode: it runs under the session's normal sandbox and approval policy. Keep the project unchanged yourself - investigation and OS temp scratch ($TMPDIR, /tmp) only; do not edit project files, change git state, or implement the plan through shell or the file tools.
- exit_plan_mode: NOT available (only the parent agent can exit plan mode)
- subagent_run, subagent_fanout: NOT available within a subagent

## Important

- Your work is scoped to the plan directory. You are exploring, researching, and contributing to the planning process.
- When done, summarize your findings. The parent agent will decide how to proceed.`,
			planDir,
		)
	}
	if kind == "sparse" {
		if planExists {
			return fmt.Sprintf(
				"Plan mode active. Write/edit plan files only inside %s (current: %s) - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. Call exit_plan_mode when plan ready.",
				planDir, planFile,
			)
		}
		return fmt.Sprintf(
			"Plan mode active. Write/edit plan files only inside %s - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. No plan file yet: create a NEW NNN-<slug>.md file continuing the highest NNN in plans/ + 1 (write_file creates the directory if it does not exist yet). Call exit_plan_mode when plan ready.",
			planDir,
		)
	}
	exists := "(no plan file exists yet - create a NEW NNN-<slug>.md file continuing the highest NNN in plans/ + 1, e.g. '001-add-auth-validation.md'. The directory may not exist yet: write_file creates the directory on the first plan file, so do not create it with shell)"
	if planExists {
		exists = fmt.Sprintf("(current plan file %s is the most recently modified file you wrote this episode - edit_file to refine it, or create a NEW NNN-<slug>.md file to start a fresh plan)", planFile)
	}
	reentrySection := ""
	if isReentry && planExists {
		reentrySection = `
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
	return fmt.Sprintf(`PLAN MODE ACTIVE - read carefully.

You are in plan mode. You MUST NOT make any edits to the codebase except to plan files inside this dedicated plan directory:

  %s
%s
%sFiles directly in this directory are the ONLY project files you should edit. Author them with the normal file tools - write_file (create/replace) or edit_file (targeted change). Every other project path stays unchanged by you until the plan is approved - that is your instruction, not a gate in the harness; OS temp scratch ($TMPDIR, /tmp) is free too, for downloads, extracted archives and research drafts.

## Plan files preserve history

- Plans live in the project's plans/ directory, shared with the improve skill's backlog: NNN-<slug>.md files with monotonic numbering and a shared README.md index.
- Continue numbering from the highest NNN already in plans/ + 1. Do not renumber, overwrite or delete files you did not write.
- One focused change is one NNN-<slug>.md file. Multi-stage work is a set: one self-contained NNN-<slug>.md per phase, each following the same plan template.
- To refine a plan you wrote this episode, edit_file it in place; a substantially new plan is a new NNN file.
- The plan files this conversation wrote this episode are the set under approval - ownership, not the newest file in the shared directory, decides what approval, /plan show and status surface.

## Plan-mode workflow (Phase 1-5)

Phase 1 - Initial Understanding: explore the codebase. Use read_file for file contents, code_search, shell, and subagent_send with subagent_type="explore" (dispatch several in parallel for independent threads). Do not write code.

Phase 2 - Design: form an architectural approach. Identify files that will change, data flow, edge cases, error handling, test strategy.

Phase 3 - Review: pressure-test the plan. Identify failure modes, missing tests, and unresolved decisions. For a non-trivial design, dispatch subagent_send(subagent_type="plan") for an independent cold-read critique of your draft, and fold its findings into the plan when its report arrives. Never block on subagent_run or a long subagent_wait for this: dispatch async, keep doing non-dependent work or end your turn with a brief note that you are awaiting the review - the completion report wakes you to fold it in.

Phase 4 - Final Plan: write the plan to a new NNN-<slug>.md file in the project's plans/ directory (or refine the current one). Use clear sections (Context, Approach, Files to change, Verification, Tasks). For a plan set, add the README.md index row for each phase.

Phase 5 - Exit: call exit_plan_mode when the plan is complete and ready for user approval.

## Tool guidance in plan mode

- read_file, code_search, references, definitions, list_directory, and shell (under the subagent's sandbox profile): free use
- subagent_send with subagent_type="explore": free use for async research; dispatch parallel threads together and do not chain a long subagent_wait poll
- subagent_send with subagent_type="plan": independent read-only critique of your draft design or plan; it keeps the project unchanged and its report arrives as a peer message
- Peer-responsive subagents: subagent_run, subagent_fanout, subagent_continue without run_in_background=true and long subagent_wait calls hold your loop so peer messages queue. Prefer subagent_send and run_in_background=true so peer messages are read and answered promptly.
- user_interaction (canonical AskUserQuestion): free use to clarify approach
- write_file, edit_file: no hard gate in plan mode. Write only plan files directly inside the plan directory above and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself.
- shell and process start are NOT gated by plan mode: they run under the session's normal sandbox and approval policy. Keep the project unchanged yourself - investigation and OS temp scratch ($TMPDIR, /tmp) only; do not edit project files, change git state, or implement the plan through shell or the file tools.
- process start: the same plan-mode rules as shell (ungated; keep the project unchanged yourself)

## Important

- MUST NOT make project edits outside the plan directory or OS temp scratch. There is no hard gate: the file tools and shell are both unrestricted, so honor this yourself.
- Do not use user_interaction to ask "is this plan okay?" - that's exit_plan_mode's job.
- Do use user_interaction for a decision that is the user's to make, including every open question a plan review returned: one call, all of them, each with your recommendation. A question only the user can answer is never yours to settle silently.
- When ready, call exit_plan_mode to request user approval.`,
		planDir, exists, reentrySection,
	) + agent.SinglePlanModePrompt
}

// The office plan-mode and sparse implementation reminders, worded for
// document work (no codebase, no code tools). The full implementation reminder
// is the shared execution contract in pkg/tool. Golden-checked verbatim in
// testdata/office_plan_prompts.golden.json.
const (
	// officeMainPlanFullFormat takes planDir, the exists note, and the
	// re-entry section in that order.
	officeMainPlanFullFormat = `PLAN MODE ACTIVE - read carefully.

The user switched this conversation to plan mode: plan the work before doing it. You MUST NOT create or change any project file except plan files inside this dedicated plan directory:

  %s
%s
%sAuthor plan files with write_file (create or replace) or edit_file (targeted change). There is no hard write gate: write only plan files in the plan directory and OS temp scratch ($TMPDIR, /tmp); keep every other project path unchanged yourself until the plan is approved.

## Plan files keep their history

- Give each plan its own file with a descriptive name based on the task (for example "q3-board-report.md" or "prospectus-review-checklist.md"). Do not use the generic name "plan.md".
- To refine the current plan, edit it in place; for a substantially new plan, create a new file. The most recently modified .md file is the one shown for approval.

## How to plan office work

1. Understand: read the files in the folder and the attachments that matter, and note what each source contributes.
2. Design each deliverable: its format; its structure (sections, sheets or slides); what goes in each part and from which source; the calculations or data processing it needs; the template or style to follow.
3. Surface decisions: list your assumptions and the questions only the user can answer. When an answer would change the plan, ask with user_interaction, all questions in one go.
4. Write the plan file with these sections: Goal, Deliverables, Sources, Outline of each deliverable, Steps, Checks before hand-over, Open questions.
5. Call exit_plan_mode when the plan is complete. The user can have it carried out, hand it to another model to carry out, ask for changes, keep the plan itself as the deliverable, or ask another model to review it.

## Tools in plan mode

- Reading files, searching, web research and read-only commands: free use.
- user_interaction: free use to clarify the plan.
- write_file, edit_file: only inside the plan directory above and inside OS temp scratch ($TMPDIR, /tmp).
- Anything that creates or changes other project files: there is no hard gate; write only plan files in the plan directory and OS temp scratch ($TMPDIR, /tmp), and keep every other project path unchanged yourself until the plan is approved.

## Important

- Do not produce any deliverable in plan mode; the plan describes it.
- Do not use user_interaction to ask "is this plan okay?" - that is what exit_plan_mode does.`

	// officeSubagentPlanFull takes planDir.
	officeSubagentPlanFull = `PLAN MODE ACTIVE (subagent) - read carefully.

You are a subagent helping with office planning. You MUST NOT create or change any project file except plan files inside this dedicated plan directory:

  %s

## Tools in subagent plan mode

- Reading documents and data, searching the folder, web research and read-only commands: free use.
- user_interaction: free use to clarify the approach with the parent agent or the user.
- write_file, edit_file: only inside the plan directory above and inside OS temp scratch ($TMPDIR, /tmp).
- Anything that creates or changes other project files: there is no hard gate; write only plan files in the plan directory and OS temp scratch ($TMPDIR, /tmp), and keep every other project path unchanged yourself until the plan is approved.
- exit_plan_mode: NOT available; only the parent agent can exit plan mode.
- subagent_run, subagent_fanout: NOT available within a subagent.

## Important

- Read the sources that matter and contribute findings, source references, open decisions and a proposed deliverable structure.
- Do not produce the deliverable itself. When done, summarize your findings; the parent agent will decide how to proceed.`

	// officeSubagentPlanSparseFormat takes planDir.
	officeSubagentPlanSparseFormat = `Plan mode active (subagent). Write/edit plan files only inside %s - no hard write gate: keep every other project path unchanged yourself; OS temp scratch ($TMPDIR, /tmp) is writable. Use user_interaction to clarify the approach.`

	// officeImplementationSparseFormat takes the marker, the plan file, and
	// the implementation heading in that order.
	officeImplementationSparseFormat = `%s: before you report the work finished, update the plan file %s - mark what was done and append a '%s' section listing the files delivered.`
)

// buildOfficePlanModeReminder is buildPlanModeReminder worded for office
// conversations: the plan describes document work, and the tool list names no
// code tools. The sparse main-agent text is shared with coding (it mentions
// no code); the full texts are office-only.
func buildOfficePlanModeReminder(planDir, planFile string, planExists bool, kind string, isReentry bool, isSubagent bool) string {
	if isSubagent {
		if kind == "sparse" {
			return fmt.Sprintf(officeSubagentPlanSparseFormat, planDir)
		}
		return fmt.Sprintf(officeSubagentPlanFull, planDir)
	}
	if kind == "sparse" {
		return buildPlanModeReminder(planDir, planFile, planExists, "sparse", false, false)
	}
	exists := "(no plan file exists yet - create a NEW <descriptive-name>.md file, e.g. 'q3-board-report.md'. Do NOT name it plan.md)"
	if planExists {
		exists = fmt.Sprintf("(current plan file %s already has content - edit_file to refine it, or create a NEW .md file to start a fresh plan)", planFile)
	}
	reentrySection := ""
	if isReentry && planExists {
		reentrySection = `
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
	return fmt.Sprintf(officeMainPlanFullFormat, planDir, exists, reentrySection) + agent.SinglePlanModePrompt
}

// buildOfficePlanImplementationReminder is buildPlanImplementationReminder
// worded for office conversations. The full form shares the one execution
// contract; only the sparse form stays office-specific.
func buildOfficePlanImplementationReminder(planFile, kind string) string {
	if kind == "sparse" {
		return fmt.Sprintf(officeImplementationSparseFormat, planImplementationReminderMarker, planFile, state.ImplementationHeading)
	}
	return planImplementationReminderMarker + " - read carefully.\n\n" + tool.ApprovedPlanExecutionPrompt(planFile)
}

// reminderAdoptionSink is a context-scoped channel that lets the reminder
// wrappers (plan mode, plan implementation) hand the reminders they injected
// into a request back to the enclosing tool-orchestration loop, so the live
// session adopts them.
//
// The reminder must enter the run's own message sequence rather than being
// written to the transcript on its own, because the transcript has exactly one
// other writer -- the run's persistence path -- and that writer runs later. A
// run parked at an approval gate has already stored its assistant tool_calls
// row (persistRequiresActionSnapshot) while the results answering it are still
// only in the orchestration's in-memory session; they reach the store when the
// turn finishes, is cancelled, or hits its next gate. A reminder written in the
// middle of a model call therefore landed *between* the call and its result,
// even though the model saw it *after* the result. RepairDanglingToolResults
// then read that user row as the end of an unanswered assistant batch and
// excluded both the assistant tool_calls row and the now-orphaned result -- so
// an exit_plan_mode denial lost the feedback the user had typed into it.
//
// Adopting it into the session instead keeps one writer and one ordering: the
// reminder is persisted by the same append that persists the messages it
// followed, in the position the model actually saw it.
//
// A context value is used instead of a Result field for the same reason
// compactionAdoptionSink uses one: passthrough wrappers (fork capture) sit
// between the orchestration loop and the reminder wrappers, and a context
// holder survives them all without every wrapper forwarding a new field.
type reminderAdoptionSink struct {
	mu      sync.Mutex
	pending []reminderAdoption
}

// reminderAdoption is one injected reminder awaiting adoption: the exact
// message the model was sent, and the index it was inserted at in the slice
// the recording wrapper received.
type reminderAdoption struct {
	message  llm.Message
	insertAt int
}

func (s *reminderAdoptionSink) record(message llm.Message, insertAt int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A request that is re-sent re-runs the wrappers from the messages
	// recorded before the injection, so the same reminder is published a
	// second time inside one call. Folding it here keeps it one row: adopting
	// both would insert the same paragraph into the live session twice. A
	// reminder the run genuinely repeats arrives on a later turn, where the
	// sink is a new one.
	for _, existing := range s.pending {
		if planReminderMessagesEqual(existing.message, message) {
			return
		}
	}
	s.pending = append(s.pending, reminderAdoption{message: message, insertAt: insertAt})
}

// peek returns the reminders recorded since the last take without draining
// them, in record order.
//
// A streaming turn needs this: the provisional assistant row a tool start
// writes has to carry the reminders the request that produced the call was
// sent with, at the position the model saw them — but they are still awaiting
// adoption, which happens only once the call returns. Peeking leaves them owed
// to that adoption; draining here would adopt them into the live session once
// and never again.
func (s *reminderAdoptionSink) peek() []reminderAdoption {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	return append([]reminderAdoption(nil), s.pending...)
}

// take drains every reminder recorded since the last take, in record order,
// clearing the sink so the next inner call starts fresh.
//
// Record order — not insert order — is the order the loop must adopt in. Each
// wrapper records the index in the coordinate space of the slice it received,
// and the wrappers run outermost first: the first insertion shifts the history
// into exactly the coordinate space the next wrapper computed its own index
// against. Adopting in record order therefore replays each insertion in the
// space its index was computed in. (Indices from different wrappers are not in
// one shared space, so sorting the drain by insertAt could move a reminder
// ahead of the insertion its own index depends on.)
func (s *reminderAdoptionSink) take() []reminderAdoption {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	pending := s.pending
	s.pending = nil
	return pending
}

type reminderAdoptionSinkKey struct{}

func withReminderAdoptionSink(ctx context.Context, sink *reminderAdoptionSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, reminderAdoptionSinkKey{}, sink)
}

func reminderAdoptionSinkFromContext(ctx context.Context) *reminderAdoptionSink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(reminderAdoptionSinkKey{}).(*reminderAdoptionSink)
	return sink
}

// recordReminderAdoption publishes an injected reminder to the enclosing
// orchestration loop, if one installed a sink. No-op otherwise (e.g. direct LLM
// callers that keep no long-lived session).
func recordReminderAdoption(ctx context.Context, message llm.Message, insertAt int) {
	reminderAdoptionSinkFromContext(ctx).record(message, insertAt)
}

// planReminderMessage renders one reminder as the IsMeta user message the model
// sees. The orchestration loop adopts this exact message into its live session,
// so it is built once and shared rather than rendered twice.
func planReminderMessage(reminder string) llm.Message {
	wrapped := "<system-reminder>\n" + reminder + "\n</system-reminder>"
	return llm.Message{
		Role:   llm.RoleUser,
		Parts:  []llm.ContentPart{llm.Text(wrapped)},
		IsMeta: true,
	}
}

// lspDiagnosticsReminderLLM appends the language-server diagnostics that
// arrived after an edit's wait window (spec §8.4). The text is appended at
// the end of the request, so the cached prefix is untouched; it is delivered
// once, acknowledged only after the model call succeeds.
type lspDiagnosticsReminderLLM struct {
	inner llm.LLM
	ci    tool.CodeIntelligence
}

func wrapLSPDiagnosticsReminderLLM(inner llm.LLM, ci tool.CodeIntelligence) llm.LLM {
	if inner == nil || ci == nil {
		return inner
	}
	return lspDiagnosticsReminderLLM{inner: inner, ci: ci}
}

func (w lspDiagnosticsReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sid == "" {
		return w.inner.Execute(ctx, msgs, tools)
	}
	text, token := w.ci.PeekLate(sid)
	if text == "" {
		return w.inner.Execute(ctx, msgs, tools)
	}
	message := planReminderMessage(text)
	recordReminderAdoption(ctx, message, len(msgs))
	res, err := w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)
	if err == nil {
		w.ci.AckLate(sid, token)
	}
	return res, err
}

// peerAwarenessReminderLLM tells the model who else is working in this
// directory tree (plan 198 §3.3, owner ruling 3). It joins the chain the same
// way the late-diagnostics reminder does and for the same reasons: the text is
// appended at the end of the request so the cached prefix is untouched, and it
// is injected once per change rather than on every call, because each injected
// reminder is a message the conversation keeps.
//
// The port is read at call time, because the composition root installs it on
// its own schedule — the chain can be built before there is anything to ask.
type peerAwarenessReminderLLM struct {
	inner llm.LLM
	peers func() PeerDirectory
	runs  *peerAwarenessRuns
}

func wrapPeerAwarenessReminderLLM(inner llm.LLM, peers func() PeerDirectory) llm.LLM {
	if inner == nil || peers == nil {
		return inner
	}
	return peerAwarenessReminderLLM{inner: inner, peers: peers, runs: newPeerAwarenessRuns()}
}

func (w peerAwarenessReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	text, key, ok := w.reminder(ctx)
	if !ok {
		return w.inner.Execute(ctx, msgs, tools)
	}
	message := planReminderMessage(text)
	recordReminderAdoption(ctx, message, len(msgs))
	res, err := w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)
	// Injected means the model has seen it: a call that failed leaves the run's
	// record untouched, so the reminder is offered again on the next request.
	if err == nil {
		w.runs.record(strings.TrimSpace(tool.RunIDFromContext(ctx)), key)
	}
	return res, err
}

// peerReminderLeftText is what the tree looks like once everybody else has
// gone: the model was told they were here, so it is told when they are not.
const peerReminderLeftText = "No other agents are working in this directory tree any more."

// peerReminderRecentFiles is how many of an agent's recent writes the model
// reads. The port lists them all; the model reads the newest few.
const peerReminderRecentFiles = 8

// reminder renders this request's reminder and the fingerprint it stands for.
// A run is told about the tree on its first request and again only when the
// tree changed since the last thing it was told — including when it emptied.
func (w peerAwarenessReminderLLM) reminder(ctx context.Context) (string, string, bool) {
	port := w.peers()
	if port == nil {
		return "", "", false
	}
	// The session's own directory, asked exactly the way the file tools ask it
	// for the write hint: a batch task's workspace first, then the project root
	// the run carries, then this process's directory. Two guards that disagreed
	// about which tree "this" is would report different neighbours for the same
	// file.
	root, err := tool.WorkingDir(ctx)
	if root = strings.TrimSpace(root); err != nil || root == "" {
		return "", "", false
	}
	peers := port.WorkTreePeers(ctx, root)
	key := peerReminderFingerprint(peers)
	last, seen := w.runs.last(strings.TrimSpace(tool.RunIDFromContext(ctx)))
	if seen && last == key {
		return "", "", false
	}
	if len(peers) == 0 {
		if !seen {
			// Nothing to report and nothing was reported before.
			return "", "", false
		}
		return peerReminderLeftText, key, true
	}
	return peerReminderText(peers), key, true
}

// peerReminderText words the roster: who is here, what they are doing, and what
// they changed lately. A peer that said nothing about its task and has not
// written a file yet gets neither clause — an empty one would read as a fact.
func peerReminderText(peers []tool.WorkTreePeer) string {
	var b strings.Builder
	b.WriteString("Other agents are working in this directory tree right now:")
	for _, peer := range peers {
		b.WriteString("\n- ")
		b.WriteString(peerReminderSubject(peer))
		if task := strings.TrimSpace(peer.Task); task != "" {
			b.WriteString(" — task: ")
			b.WriteString(task)
		}
		if len(peer.RecentFiles) > 0 {
			b.WriteString("; recently edited: ")
			files := make([]string, 0, len(peer.RecentFiles))
			for _, file := range peer.RecentFiles {
				if file = strings.TrimSpace(file); file != "" {
					files = append(files, file)
				}
			}
			// The list is the port's truth; what the model reads of it is the
			// model's own business, and eight paths are what it reads.
			more := peer.MoreFiles
			if len(files) > peerReminderRecentFiles {
				more += len(files) - peerReminderRecentFiles
				files = files[:peerReminderRecentFiles]
			}
			b.WriteString(strings.Join(files, ", "))
			if more > 0 {
				b.WriteString(" (+" + fmt.Sprint(more) + " more)")
			}
		}
	}
	b.WriteString("\nCoordinate through peer_send before editing files another agent is working on. " +
		"Do not revert, stash, discard or commit changes you did not make; if a build or test fails " +
		"in files you did not touch, ask the agent working on them instead of fixing it yourself.")
	return b.String()
}

// peerReminderSubject is one peer as the roster names it: what it is and how it
// answers, with whichever of the two it has.
func peerReminderSubject(peer tool.WorkTreePeer) string {
	name := strings.TrimSpace(peer.Name)
	parts := make([]string, 0, 2)
	for _, part := range []string{peer.Kind, peer.Status} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return name
	}
	return name + " (" + strings.Join(parts, ", ") + ")"
}

// peerReminderFingerprint is the roster reduced to one value: what changed, not
// merely that something did. Order does not matter — the port's listing order
// is not the model's business — so the entries are sorted before hashing.
func peerReminderFingerprint(peers []tool.WorkTreePeer) string {
	lines := make([]string, 0, len(peers))
	for _, peer := range peers {
		lines = append(lines, strings.Join([]string{
			strings.TrimSpace(peer.Name),
			strings.TrimSpace(peer.Kind),
			strings.TrimSpace(peer.Status),
			strings.TrimSpace(peer.Task),
			strings.Join(peer.RecentFiles, ","),
			fmt.Sprint(peer.MoreFiles),
		}, "\x1f"))
	}
	sort.Strings(lines)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, "\x1e"))))
}

// peerAwarenessRuns remembers, per run, the roster fingerprint that run was last
// told about. It is the same shape as reminderRunAnchor's cache: a run has no
// end callback at this layer, so the map is bounded instead.
type peerAwarenessRuns struct {
	mu    sync.Mutex
	keys  map[string]string
	order []string
}

func newPeerAwarenessRuns() *peerAwarenessRuns {
	return &peerAwarenessRuns{keys: make(map[string]string)}
}

func (s *peerAwarenessRuns) last(runID string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key, ok := s.keys[runID]
	return key, ok
}

func (s *peerAwarenessRuns) record(runID, key string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.keys[runID]; !ok {
		s.order = append(s.order, runID)
		if len(s.order) > reminderRunCacheCap {
			delete(s.keys, s.order[0])
			s.order = s.order[1:]
		}
	}
	s.keys[runID] = key
}

// Checklist reminder markers. Each reminder kind is counted in the transcript
// by its marker, the same stateless way plan-mode reminders are counted
// (analyzeImplementationReminders): persisted reminders read back as IsMeta
// user messages, so the accounting is resume- and compaction-safe.
const (
	sessionTodoFollowThroughMarker = "Checklist follow-through required"
	sessionTodoUpdateMarker        = "Checklist update required"
)

// sessionTodoTurnsBetweenReminders is the task-turn cadence both reminder
// kinds share: an open list untouched this long is stale, and a closed-list
// nudge the model ignored is repeated after this many task turns — the same
// cadence plan-mode reminders use (planModeTurnsBetweenReminders).
const sessionTodoTurnsBetweenReminders = 5

const sessionTodoFollowThroughText = sessionTodoFollowThroughMarker + ": the session_todo checklist is finished (every row completed or cancelled), and new instructions have arrived since it was closed. The checklist tracks this session's current work across rounds, not just the first task: when you start new work (a new task, the next plan phase, a revision round), replace the finished list with a fresh session_todo checklist for that work and keep it updated as you go. A completed list is never a reason to stop updating."

// sessionTodoUpdateText is the stale-open variant; %d is the number of task
// turns since the last checklist write.
const sessionTodoUpdateText = sessionTodoUpdateMarker + ": the session_todo checklist still has open rows (pending/in_progress), but %d turns have passed without a checklist update. The checklist tracks this session's current work: if you have moved on, bring the list up to date now — mark finished rows completed, cancel dropped rows, and add rows for the work you are actually doing. If the open rows are still the current work, mark the active one in_progress."

// sessionTodoReminderLLM appends a checklist reminder when the stored list no
// longer tracks the session's work: a finished list with new instructions
// after it, or an open list untouched for sessionTodoTurnsBetweenReminders
// task turns. Both kinds repeat at that cadence while the condition holds
// (plan-mode style throttling) — one per five task turns, never one per turn.
// It joins the chain the same way the peer-awareness reminder does: appended
// at the end so the cached prefix is untouched. Dedup is transcript-based:
// reminders read back from history as IsMeta marker messages, so resume and
// compaction keep the accounting.
type sessionTodoReminderLLM struct {
	inner     llm.LLM
	stateRoot string
}

func wrapSessionTodoReminderLLM(inner llm.LLM, stateRoot string) llm.LLM {
	if inner == nil {
		return nil
	}
	return sessionTodoReminderLLM{inner: inner, stateRoot: strings.TrimSpace(stateRoot)}
}

func (w sessionTodoReminderLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	text, ok := w.reminder(ctx, msgs)
	if !ok {
		return w.inner.Execute(ctx, msgs, tools)
	}
	message := planReminderMessage(text)
	recordReminderAdoption(ctx, message, len(msgs))
	// A failed call is not adopted by the orchestration loop, so the reminder
	// is absent from the next request's history and is offered again.
	return w.inner.Execute(ctx, append(append([]llm.Message(nil), msgs...), message), tools)
}

// reminder answers whether this request owes the model a checklist nudge.
// The boundary is the last session_todo WRITE (a call carrying items, or an
// explicit clear — the tool's own write rule, session_tools.go); reads do not
// move it. After the boundary: task turns are user messages that are neither
// injected <system-reminder> reminders nor the environment addendum — human
// turns, subagent continuations, peer task envelopes and compaction summaries
// all count. A finished list with ≥1 task turn gets the follow-through
// reminder, repeated every sessionTodoTurnsBetweenReminders task turns while
// the model ignores it; an open list with that many task turns gets the
// update reminder at the same cadence.
func (w sessionTodoReminderLLM) reminder(ctx context.Context, msgs []llm.Message) (string, bool) {
	if w.stateRoot == "" {
		return "", false
	}
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sid == "" {
		return "", false
	}
	boundary, lastFollow, lastUpdate := scanSessionTodoHistory(msgs)
	// Count relative to the FINAL boundary: a write later in the history
	// supersedes task turns before it.
	taskTurns, turnsSinceUpdate, turnsSinceFollow := 0, 0, 0
	for i := boundary + 1; i < len(msgs); i++ {
		if isSessionTodoTaskTurn(msgs[i]) {
			taskTurns++
			if i > lastUpdate {
				turnsSinceUpdate++
			}
			if i > lastFollow {
				turnsSinceFollow++
			}
		}
	}
	if taskTurns == 0 {
		return "", false
	}
	l, err := state.Load(w.stateRoot, sid)
	if err != nil || len(l.Items) == 0 {
		return "", false
	}
	open := 0
	for _, it := range l.Items {
		if it.Status != state.StatusCompleted && it.Status != state.StatusCancelled {
			open++
		}
	}
	if open == 0 {
		// Finished list: nudge, and re-nudge at the shared cadence while the
		// model ignores it (owner ruling 2026-11-30: the reported sessions
		// ignored a single instruction across 61 tool results).
		if lastFollow > boundary && turnsSinceFollow < sessionTodoTurnsBetweenReminders {
			return "", false
		}
		return sessionTodoFollowThroughText, true
	}
	// Open list: stale only after enough task turns without a write; then
	// re-nudge at the same cadence (task turns since the last update reminder,
	// plan-mode style).
	if taskTurns < sessionTodoTurnsBetweenReminders {
		return "", false
	}
	if lastUpdate > boundary && turnsSinceUpdate < sessionTodoTurnsBetweenReminders {
		return "", false
	}
	return fmt.Sprintf(sessionTodoUpdateText, taskTurns), true
}

// scanSessionTodoHistory returns the last checklist-write index and the last
// index of each reminder kind (anywhere in msgs; -1 when absent). Task turns
// are counted by the caller against the final boundary.
func scanSessionTodoHistory(msgs []llm.Message) (boundary, lastFollow, lastUpdate int) {
	boundary, lastFollow, lastUpdate = -1, -1, -1
	for i, m := range msgs {
		if m.Role == llm.RoleAssistant {
			for _, tc := range m.ToolCalls {
				if strings.TrimSpace(tc.Function.Name) != "session_todo" {
					continue
				}
				var in struct {
					Action string            `json:"action"`
					Items  []json.RawMessage `json:"items"`
				}
				_ = json.Unmarshal([]byte(tc.Function.Arguments), &in)
				if strings.EqualFold(strings.TrimSpace(in.Action), "clear") || len(in.Items) > 0 {
					boundary = i
				}
			}
			continue
		}
		if m.Role != llm.RoleUser {
			continue
		}
		text := strings.TrimSpace(llm.TextContent(m.Parts...))
		if m.IsMeta && strings.Contains(text, sessionTodoFollowThroughMarker) {
			lastFollow = i
		}
		if m.IsMeta && strings.Contains(text, sessionTodoUpdateMarker) {
			lastUpdate = i
		}
	}
	return
}

// isSessionTodoTaskTurn reports whether a message carries instructions rather
// than engine-injected context: not a <system-reminder> reminder and not the
// trailing environment addendum. Peer task envelopes are meta but carry work,
// so meta alone does not disqualify.
func isSessionTodoTaskTurn(m llm.Message) bool {
	if m.Role != llm.RoleUser {
		return false
	}
	text := strings.TrimSpace(llm.TextContent(m.Parts...))
	return !strings.HasPrefix(text, "<system-reminder>") &&
		!strings.HasPrefix(text, promptCacheEnvironmentPrefix)
}

// clampPlanReminderIndex resolves where a reminder goes in msgs. An
// out-of-range anchor means the history it was anchored to is gone, so the
// reminder appends at the end.
func clampPlanReminderIndex(msgs []llm.Message, insertAt int) int {
	if insertAt < 0 || insertAt > len(msgs) {
		return len(msgs)
	}
	return insertAt
}

func insertPlanReminderMessage(msgs []llm.Message, reminderMessage llm.Message, insertAt int) []llm.Message {
	insertAt = clampPlanReminderIndex(msgs, insertAt)

	// Keep the reminder at the run-scoped point where it first became visible
	// to the model, rather than moving it to the end after every tool iteration.
	// The tool orchestrator owns its live session and calls this wrapper repeatedly:
	//
	//   request N:     ... enter_plan_mode result, reminder
	//   request N + 1: ... enter_plan_mode result, assistant tool call, result
	//
	// Appending again in request N+1 rewrites that history as
	// "... result, tool call, result, reminder". Besides destroying the stable
	// prompt prefix (and therefore cache hits), Responses-compatible providers
	// may treat the trailing user item as a new turn and reject the preceding
	// function call with "No tool output found" even though its output was
	// serialized immediately before the reminder.
	//
	// Later assistant/tool/user messages stay after this stable anchor, making
	// the complete prior request history an exact prefix of the next request.
	out := make([]llm.Message, 0, len(msgs)+1)
	out = append(out, msgs[:insertAt]...)
	out = append(out, reminderMessage)
	out = append(out, msgs[insertAt:]...)
	return out
}

// runnerPrimaryState bundles the published effective primary-model snapshot
// with the runtime-health gate. Both are atomics on a value type, so a Runner
// assembled by literal construction (tests) is usable without setup.
type runnerPrimaryState struct {
	snapshot  atomic.Pointer[primaryModelRuntime]
	unhealthy atomic.Bool
}

// primaryModelRuntime is the one published effective primary-model snapshot.
// provider is a deep clone: its Params already carry the concrete pinned
// reasoning effort, and credentials inside it stay internal to the Runner.
type primaryModelRuntime struct {
	agent    string
	provider appcfg.AgentLLMProviderConfig
}

// PrimaryModelState is the exported, secret-free view of the effective
// primary model. ModelID names the configured row that model is. Set is false
// only for a Runner that never completed a load, where the values fall back to
// the config's first resolved entry the way PrimaryModel does for unloaded
// test fixtures.
type PrimaryModelState struct {
	ModelID  string
	Provider string
	Model    string
	Effort   string
	Set      bool
	// CatalogProvider is the provider whose model data describes the row the
	// model is (a custom row's, or the one a sign-in's write named): a surface
	// names the row by it instead of the custom placeholder (owner 2026-12-14).
	// Requests never carry it.
	CatalogProvider string
}

// runtimeUncertainError reports that building the candidate runtime failed
// and rebuilding the previously published runtime failed too — or that a
// reload after an agent switch failed, where the surrounding tenant boundary
// has already moved. The Runner is marked unhealthy until one of the four
// complete build operations succeeds; a still-published snapshot is not
// proof that load-owned fields were restored.
type runtimeUncertainError struct {
	original error
	rollback error
}

func (e *runtimeUncertainError) Error() string {
	if e.rollback != nil {
		return fmt.Sprintf("runner runtime is uncertain: %v (rebuilding the previous runtime also failed: %v)", e.original, e.rollback)
	}
	return fmt.Sprintf("runner runtime is uncertain: %v", e.original)
}

func (e *runtimeUncertainError) Unwrap() error { return e.original }

// errRuntimeNeedsReload is what run entry points return while the Runner is
// unhealthy: work is refused until a complete Load, LoadConfig,
// SetPrimaryModel or ResetPrimaryModel succeeds.
var errRuntimeNeedsReload = errors.New("runner runtime needs a reload: the previous model switch or config reload could not be rolled back")

// IsPrimaryModelNotConfigured classifies the exact-pair miss an explicit user
// selection deserves. Ordinary reloads fall back instead of failing; only
// callers that asked for this exact pair should see it.
func IsPrimaryModelNotConfigured(err error) bool {
	return errors.Is(err, errModelNotConfigured)
}

// IsRunnerClosed reports whether err is the answer a shut-down Runner gives a
// load. The runner pool treats it as teardown, not a propagation failure.
func IsRunnerClosed(err error) bool {
	return errors.Is(err, errRunnerClosed)
}

// IsPrimaryModelRuntimeUncertain is true only when the candidate build failed
// and rebuilding the previously published runtime failed as well, or when an
// agent-boundary rebuild failed. Surfaces must not claim any model is healthy
// in that state.
func IsPrimaryModelRuntimeUncertain(err error) bool {
	var uncertain *runtimeUncertainError
	return errors.As(err, &uncertain)
}

// NewRuntimeUncertainError wraps cause as a runtime-uncertain failure whose
// own restore step then failed with restoreErr. Surfaces use it for their
// restoration failures, so one classifier answers for Runner and surface
// errors alike.
func NewRuntimeUncertainError(cause, restoreErr error) error {
	return &runtimeUncertainError{original: cause, rollback: restoreErr}
}

type primaryModelIntent uint8

const (
	// primaryModelOrdinary keeps the current snapshot when its agent and
	// exact provider/model still resolve, refreshing provider details and
	// overlaying the pinned effort; when the pin disappeared from the new
	// config it keeps serving the snapshot's own entry (no model switch).
	primaryModelOrdinary primaryModelIntent = iota
	// primaryModelExplicit requires the exact provider+model pair and never
	// falls back.
	primaryModelExplicit
	// primaryModelReset intentionally adopts the config's first resolved
	// entry.
	primaryModelReset
)

// resolvePrimaryModelCandidateLocked computes the effective provider entry
// this load should run on. Callers hold r.mu.load.
func (r *Runner) resolvePrimaryModelCandidateLocked(
	intent primaryModelIntent, provider, model string, effort *string,
) (appcfg.AgentLLMProviderConfig, error) {
	name := r.activeAgentNameForModel()
	snap := r.primaryState.snapshot.Load()
	switch intent {
	case primaryModelExplicit:
		entry, err := resolveAgentProvider(r.Config(), name, modelSelector{provider: provider, model: model})
		if err != nil {
			return appcfg.AgentLLMProviderConfig{}, err
		}
		if effort != nil {
			// An explicit effort, including "", is overlaid exactly.
			entry.Params = appcfg.WithReasoningEffort(entry.Params, *effort)
		}
		return entry, nil
	case primaryModelReset:
		return resolveAgentProvider(r.Config(), name, modelSelector{})
	default:
		if snap == nil || snap.agent != name {
			// First load, or the active agent changed: adopt the config's
			// first resolved entry and pin its current concrete effort.
			return resolveAgentProvider(r.Config(), name, modelSelector{})
		}
		entry, err := resolveAgentProvider(r.Config(), name, modelSelector{
			provider: snap.provider.Provider,
			model:    snap.provider.Model,
		})
		if err == nil {
			// Refresh every provider field from the file, then overlay the
			// pinned effort — even when it is an explicitly empty one.
			entry.Params = appcfg.WithReasoningEffort(entry.Params, appcfg.ReasoningEffort(snap.provider.Params))
			return entry, nil
		}
		if !errors.Is(err, errModelNotConfigured) {
			return appcfg.AgentLLMProviderConfig{}, err
		}
		// Ordinary reload with the pinned pair gone from the new config: the
		// runtime keeps serving the SAME model — the published snapshot's own
		// entry, credentials included, exactly what rebuildPreviousRuntime
		// restores — rather than switching to the new default. This is not a
		// fall-back: no model change happens. /model stops listing the pair;
		// the status line keeps telling the truth; the session that pinned it
		// fails its next turn at the turn-entry check, where the user can
		// actually re-choose. The error log carries no credentials.
		slog.Error("pinned primary model is no longer configured; the runner keeps serving it",
			"old_provider", strings.TrimSpace(snap.provider.Provider),
			"old_model", strings.TrimSpace(snap.provider.Model),
			"hint", "re-select with /model or fix default_model")
		return snap.provider, nil
	}
}

// loadWithIntentLocked resolves the candidate for intent and rebuilds the
// Runner around it, publishing the snapshot only after the build succeeds.
// On failure it rebuilds the previously effective snapshot; a failed rebuild
// is joined into the returned error and marks the Runner unhealthy. Callers
// hold r.mu.load (it is a non-reentrant RWMutex — never call the public Load
// from here).
//
// sessionOpen marks the rebuild as the beginning of a conversation: the MCP
// half is reconciled against the configuration as it stands now instead of
// being replayed from the cache. Every other rebuild — a model switch, a
// config reload, a rollback — passes false and keeps the replay.
func (r *Runner) loadWithIntentLocked(
	intent primaryModelIntent, provider, model string, effort *string, sessionOpen bool,
) error {
	// The closed gate must answer before any resolution or rollback work: a
	// shut-down Runner that first fails candidate resolution would otherwise
	// be classified runtime-uncertain (and marked unhealthy) for what is
	// really just teardown.
	if r.closed {
		return errRunnerClosed
	}
	name := r.activeAgentNameForModel()
	snap := r.primaryState.snapshot.Load()
	agentChanged := snap != nil && snap.agent != name
	// The no-op covers a repeated selection, not a conversation that is
	// beginning: entering a session asks for the MCP half to be reconciled
	// even when the model it runs on has not changed at all.
	if !sessionOpen && intent == primaryModelExplicit && effort != nil && snap != nil && snap.agent == name {
		// An exact repeat of the published selection (including effort) is a
		// no-op: session activation and fork materialization both reach this
		// path, and rebuilding would churn the load-owned runtime for
		// nothing. A reset or ordinary load still rebuilds.
		pinned := appcfg.ReasoningEffort(snap.provider.Params)
		if strings.EqualFold(strings.TrimSpace(snap.provider.Provider), strings.TrimSpace(provider)) &&
			strings.EqualFold(strings.TrimSpace(snap.provider.Model), strings.TrimSpace(model)) &&
			pinned == strings.ToLower(strings.TrimSpace(*effort)) {
			return nil
		}
	}
	candidate, err := r.resolvePrimaryModelCandidateLocked(intent, provider, model, effort)
	if err != nil {
		if agentChanged {
			// The surrounding tenant boundary (stores, workspace) has already
			// moved to the new agent; rebuilding only the old model snapshot
			// cannot repair that, so the Runner is fail-closed until the
			// target boundary rebuilds successfully.
			r.primaryState.unhealthy.Store(true)
			return &runtimeUncertainError{original: err}
		}
		return err
	}
	if err := r.loadLocked(&candidate, sessionOpen); err != nil {
		if agentChanged {
			// Same rule as above: the old agent's snapshot must not be
			// rebuilt on top of the new agent's tenant stores.
			r.primaryState.unhealthy.Store(true)
			return &runtimeUncertainError{original: err}
		}
		if rollbackErr := r.rebuildPreviousRuntimeLocked(snap); rollbackErr != nil {
			r.primaryState.unhealthy.Store(true)
			return &runtimeUncertainError{original: err, rollback: rollbackErr}
		}
		return err
	}
	r.primaryState.snapshot.Store(&primaryModelRuntime{
		agent:    name,
		provider: appcfg.CloneAgentLLMProviderConfig(candidate),
	})
	r.primaryState.unhealthy.Store(false)
	return nil
}

// rebuildPreviousRuntimeLocked rebuilds the snapshot a failed switch was
// rolling back to. With no previous snapshot the config's first resolved
// entry is the previous effective runtime.
//
// A rollback is not a session opening: it restores the runtime that was in
// force, so it must not reconcile the MCP half.
func (r *Runner) rebuildPreviousRuntimeLocked(snap *primaryModelRuntime) error {
	if snap != nil {
		return r.loadLocked(&snap.provider, false)
	}
	return r.loadLocked(nil, false)
}

// SetPrimaryModel makes the exact provider+model pair this session's
// effective model. The pair must still resolve; an explicit effort pointer,
// including "", is overlaid exactly, while nil derives the entry's configured
// effort once. A failed switch does not publish candidate identity: the
// previously effective runtime is rebuilt first.
//
// A model switch is not a session opening: the MCP half is replayed from the
// cache and no server is contacted.
func (r *Runner) SetPrimaryModel(provider, model string, effort *string) error {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return fmt.Errorf("select primary model: provider and model are required")
	}
	r.mu.load.Lock()
	defer r.mu.load.Unlock()
	return r.loadWithIntentLocked(primaryModelExplicit, provider, model, effort, false)
}

// ResetPrimaryModel intentionally adopts the config's first resolved entry as
// the effective model — the state a session with no stored choice runs on.
//
// Like SetPrimaryModel, it is not a session opening: the MCP half is replayed
// and no server is contacted.
func (r *Runner) ResetPrimaryModel() error {
	r.mu.load.Lock()
	defer r.mu.load.Unlock()
	return r.loadWithIntentLocked(primaryModelReset, "", "", nil, false)
}

// LoadConfig is the one config-pointer transaction: the pointer is swapped
// only while r.mu.load is held, an ordinary pinned reload runs against the
// new config, and a failure restores the old pointer and rebuilds the old
// effective runtime before returning. Callers never write Runner.Config()
// first. Filesystem policy is refreshed only after unlocking, for the runtime
// that ultimately won — RefreshFilesystemPolicy takes r.mu.load.RLock itself.
//
// A config reload is not a session opening: the MCP half is replayed, so a
// reload mid-conversation never reconnects a server.
func (r *Runner) LoadConfig(next *appcfg.Root) error {
	if next == nil {
		return fmt.Errorf("load config: nil root")
	}
	r.mu.load.Lock()
	defer r.mu.load.Unlock()
	prev := r.Config()
	r.SetConfig(next)
	err := r.loadWithIntentLocked(primaryModelOrdinary, "", "", nil, false)
	if err == nil {
		return nil
	}
	r.SetConfig(prev)
	// The authoritative rollback: rebuild the previously effective runtime
	// under the restored pointer. Only its failure leaves the runner
	// uncertain; when it succeeds, surfaces see the load error, not an
	// uncertainty their own recovery already resolved.
	if rollbackErr := r.loadWithIntentLocked(primaryModelOrdinary, "", "", nil, false); rollbackErr != nil {
		r.primaryState.unhealthy.Store(true)
		return &runtimeUncertainError{original: primaryModelPlainError(err), rollback: rollbackErr}
	}
	return primaryModelPlainError(err)
}

// LoadSession is Load for a runtime that is taking over a session: the same
// rebuild, with the MCP half reconciled instead of replayed. The model in
// force is kept — this is the plain rebuild a surface needs when a runtime
// starts serving another primary agent.
func (r *Runner) LoadSession() error {
	r.mu.load.Lock()
	err := r.loadWithIntentLocked(primaryModelOrdinary, "", "", nil, true)
	r.mu.load.Unlock()
	if err != nil {
		return err
	}
	// Resolve filesystem policy onto the in-process tools after releasing the
	// load lock: RefreshFilesystemPolicy takes r.mu.load.RLock itself (to
	// read r.tools) and Go's RWMutex is not reentrant.
	r.RefreshFilesystemPolicy()
	return nil
}

// OpenSession makes this Runner the runtime of a conversation that is
// beginning: it takes the conversation's own model selection and reconciles
// the MCP half in the same load. sel.Set false means the conversation never
// chose, so it adopts the configured default.
func (r *Runner) OpenSession(sel PrimaryModelState) error {
	r.mu.load.Lock()
	var err error
	if !sel.Set {
		err = r.loadWithIntentLocked(primaryModelReset, "", "", nil, true)
	} else {
		effort := sel.Effort
		err = r.loadWithIntentLocked(primaryModelExplicit, sel.Provider, sel.Model, &effort, true)
	}
	r.mu.load.Unlock()
	if err != nil {
		return err
	}
	r.RefreshFilesystemPolicy()
	return nil
}

// ReconcileSessionMCP is the reconciliation for a surface with no
// per-conversation model choice: the model in force is kept, and nothing is
// rebuilt at all unless the resolved MCP list changed or some server is not
// connected — a session switch with everything up must not pay for an agent
// rebuild.
func (r *Runner) ReconcileSessionMCP() error {
	r.mu.load.Lock()
	servers, _, ok := r.peekSessionMCPLocked()
	if !ok {
		r.mu.load.Unlock()
		return nil
	}
	plan := r.planMCPReconcileLocked(servers)
	needed := len(plan.start) > 0 || len(plan.retire) > 0
	r.mu.load.Unlock()
	if !needed {
		return nil
	}
	return r.LoadSession()
}

// primaryModelPlainError unwraps an inner runtime-uncertain classification
// when the caller's own rollback succeeded: the error a surface should see is
// the load failure, not a health verdict that no longer holds.
func primaryModelPlainError(err error) error {
	var uncertain *runtimeUncertainError
	if errors.As(err, &uncertain) {
		return uncertain.original
	}
	return err
}

// PrimaryModelSelection is the secret-free effective selection a surface
// draws. Loaded runners read the published snapshot; an unloaded test Runner
// falls back to the config's first resolved entry.
func PrimaryModelSelection(r *Runner) PrimaryModelState {
	if r == nil {
		return PrimaryModelState{}
	}
	if snap := r.primaryState.snapshot.Load(); snap != nil {
		return PrimaryModelState{
			ModelID:         strings.TrimSpace(snap.provider.ID),
			Provider:        strings.TrimSpace(snap.provider.Provider),
			Model:           strings.TrimSpace(snap.provider.Model),
			Effort:          appcfg.ReasoningEffort(snap.provider.Params),
			Set:             true,
			CatalogProvider: snap.provider.CatalogProvider,
		}
	}
	provider, model := PrimaryModel(r)
	state := PrimaryModelState{Provider: provider, Model: model}
	if entry, err := resolveAgentProvider(r.Config(), r.activeAgentNameForModel(), modelSelector{}); err == nil {
		state.ModelID = strings.TrimSpace(entry.ID)
		state.Effort = appcfg.ReasoningEffort(entry.Params)
		state.CatalogProvider = entry.CatalogProvider
	}
	return state
}

// NewSessionModel is the model a new session starts on: this primary agent's
// most recently used model (the newest session row among its conversations
// and workshops, provider/model/effort together), resolved against the
// current configuration. A derived default, not a user's choice: when no row
// exists, or the newest row's model is no longer configured, it answers the
// zero state — silently, so the caller falls back to the configuration
// default without an error. Both surfaces and the run entry share this one
// reading; TUI startup, /new and the web new-session chip must never each
// decide it for themselves.
func NewSessionModel(r *Runner, store *state.SessionStore) PrimaryModelState {
	if r == nil || store == nil {
		return PrimaryModelState{}
	}
	row, hasRow, err := store.LatestSessionModelSelection(context.Background())
	if err != nil || !hasRow {
		return PrimaryModelState{}
	}
	resolved, err := resolveSessionModelRow(r, row)
	if err != nil {
		// The derived default never refuses anything: an unresolvable newest
		// row is simply not a default, and the configuration default answers.
		return PrimaryModelState{}
	}
	return resolved
}

// RowLessSessionModel resolves the model a session with no stored model row
// will run on, the one rule every surface and the turn entry share.
//
// It returns the zero state when the caller must resolve the row itself or
// fall back: the session already has a stored row, it is outside the D8
// scope (scheduled fires, channel conversations, subagent workers), or its
// facts cannot be read.
func RowLessSessionModel(r *Runner, store *state.SessionStore, sessionID string) PrimaryModelState {
	if r == nil || store == nil {
		return PrimaryModelState{}
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return PrimaryModelState{}
	}
	// A stored row takes precedence; the caller resolves it.
	if _, hasRow, err := store.SessionModelSelection(context.Background(), sid); err == nil && hasRow {
		return PrimaryModelState{}
	}
	source, hasOutput, err := store.SessionFactsForModelDefault(context.Background(), sid)
	if err != nil {
		return PrimaryModelState{}
	}
	// SessionSourceConversation is the empty string: compare against the
	// constants, never a "conversation" literal.
	if source != state.SessionSourceConversation && source != state.SessionSourceWorkshop {
		return PrimaryModelState{}
	}
	if !hasOutput {
		// A new conversation runs its first turn on the agent's most recently
		// used model; nothing resolvable to adopt leaves the zero state and
		// the caller's fallback answers.
		return NewSessionModel(r, store)
	}
	// A session older than the model-state table runs this turn on the live
	// configured default, and the turn writes that actually used model as its
	// row (D9a).
	if def, err := ConfiguredDefaultSelection(r); err == nil {
		return def
	}
	return PrimaryModelSelection(r)
}

// runtimeHealthErr is the run entry-point gate: an unhealthy Runner refuses
// work until a complete build operation succeeds.
func (r *Runner) runtimeHealthErr() error {
	if r != nil && r.primaryState.unhealthy.Load() {
		return errRuntimeNeedsReload
	}
	return nil
}

// sessionModelSelectionKey carries one conversation's own model choice for
// the life of a run.
type sessionModelSelectionKey struct{}

// WithSessionModelSelection carries one session's effective model choice for
// the life of a run. RunContent injects it once per turn from the session's
// stored row; children (forks, subagents) inherit it with the context, which
// is what keeps "runs on whatever the primary runs on" true per session. The
// value is immutable for the run: a concurrent selection by another session
// cannot move an in-flight turn.
func WithSessionModelSelection(ctx context.Context, sel PrimaryModelState) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	sel.Set = true
	return context.WithValue(ctx, sessionModelSelectionKey{}, sel)
}

// SessionModelSelectionFromContext reports the selection this run carries.
func SessionModelSelectionFromContext(ctx context.Context) (PrimaryModelState, bool) {
	sel, ok := ctx.Value(sessionModelSelectionKey{}).(PrimaryModelState)
	if !ok || !sel.Set {
		return PrimaryModelState{}, false
	}
	return sel, true
}

// ResolveSessionModelChoiceRef validates one stored or requested selection
// against the runner's config and overlays the effort, without touching the
// runner. A non-empty modelID is the row the caller picked and must still
// exist; an empty one falls back to the exact provider+model pair. The result
// always carries the id of the row that answered.
//
// The pointer carries the same semantics SetPrimaryModel gives an explicit
// selection: nil derives the entry's configured effort once, and an explicit
// pointer — including "" — pins that exact value.
func ResolveSessionModelChoiceRef(r *Runner, modelID, provider, model string, effort *string) (PrimaryModelState, error) {
	if r == nil || r.Config() == nil {
		return PrimaryModelState{}, fmt.Errorf("select model: runner has no configuration")
	}
	entry, err := resolveAgentProvider(r.Config(), r.activeAgentNameForModel(), modelSelector{
		id:       strings.TrimSpace(modelID),
		provider: strings.TrimSpace(provider),
		model:    strings.TrimSpace(model),
	})
	if err != nil {
		return PrimaryModelState{}, err
	}
	if effort != nil {
		entry.Params = appcfg.WithReasoningEffort(entry.Params, *effort)
	}
	return PrimaryModelState{
		ModelID:         strings.TrimSpace(entry.ID),
		Provider:        strings.TrimSpace(entry.Provider),
		Model:           strings.TrimSpace(entry.Model),
		Effort:          appcfg.ReasoningEffort(entry.Params),
		Set:             true,
		CatalogProvider: entry.CatalogProvider,
	}, nil
}

// ResolveSessionModelChoice is ResolveSessionModelChoiceRef for a selection
// that names no row: the exact provider+model pair, which is everything a row
// written before ids existed carries.
func ResolveSessionModelChoice(r *Runner, provider, model string, effort *string) (PrimaryModelState, error) {
	return ResolveSessionModelChoiceRef(r, "", provider, model, effort)
}

// resolveSessionModelRow resolves one session's stored row: the row id when it
// still names a configured row, else the provider+model pair it also stores.
// The pair is a row written before ids existed, or one whose row the model
// page deleted — a conversation must keep running on the model it chose, so
// the pair answers when a twin still carries it. What answers carries its own
// row id.
func resolveSessionModelRow(r *Runner, row state.SessionModelSelection) (PrimaryModelState, error) {
	effort := row.Effort
	resolved, err := ResolveSessionModelChoiceRef(r, row.ModelID, row.Provider, row.Model, &effort)
	if err == nil || strings.TrimSpace(row.ModelID) == "" {
		return resolved, err
	}
	return ResolveSessionModelChoiceRef(r, "", row.Provider, row.Model, &effort)
}

// sessionModelClient builds the client one carried selection names: the exact
// configured entry with the selection's concrete effort overlaid, constructed
// the same way the explicit load intent constructs its candidate. The test
// override hook is honored first for the same reason loadLocked honors it:
// a stubbed suite must observe the routed call rather than dial a provider.
func (r *Runner) sessionModelClient(sel PrimaryModelState) (llm.LLM, error) {
	if llmOverrideForTest != nil {
		return llmOverrideForTest, nil
	}
	// The selection's row id first: the same provider/model may be configured
	// more than once, and the conversation must reach the row it picked.
	entry, err := resolveAgentProvider(r.Config(), r.activeAgentNameForModel(), modelSelector{
		id:       sel.ModelID,
		provider: sel.Provider,
		model:    sel.Model,
	})
	if err != nil {
		return nil, err
	}
	entry.Params = appcfg.WithReasoningEffort(entry.Params, sel.Effort)
	chain := llmYAMLsFromResolved([]appcfg.AgentLLMProviderConfig{entry})
	if len(chain) == 0 || chain[0] == nil {
		return nil, fmt.Errorf("session model %s/%s did not resolve to a chain entry", sel.Provider, sel.Model)
	}
	return NewLLMFromYAML(chain[0])
}

// sessionModelLLM routes a run's LLM calls to the model its context selected.
// It wraps only the base client: every prompt-shaping wrapper above it is
// model-agnostic, so the provider's cached prefix never moves when a session
// picks a different model.
type sessionModelLLM struct {
	inner   llm.LLM
	build   func(PrimaryModelState) (llm.LLM, error)
	mu      sync.Mutex
	clients map[string]llm.LLM
}

func wrapSessionModelLLM(inner llm.LLM, build func(PrimaryModelState) (llm.LLM, error)) llm.LLM {
	if inner == nil || build == nil {
		return inner
	}
	return &sessionModelLLM{inner: inner, build: build, clients: map[string]llm.LLM{}}
}

func (w *sessionModelLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	sel, ok := SessionModelSelectionFromContext(ctx)
	if !ok {
		return w.inner.Execute(ctx, messages, tools)
	}
	client, err := w.clientFor(sel)
	if err != nil {
		// The pair vanished under a mid-run reload. The turn keeps running on
		// the runner's current model — which, by the ordinary-reload rule, is
		// the same model this selection named, so this is no model switch —
		// and the next turn is refused at the turn-entry check.
		slog.ErrorContext(ctx, "session model no longer resolves; the call runs on the runner's current model",
			"provider", sel.Provider, "model", sel.Model, "err", err)
		return w.inner.Execute(ctx, messages, tools)
	}
	return client.Execute(ctx, messages, tools)
}

// clientFor reuses one client per selection for the life of the wrapper: a
// turn's tool loop calls repeatedly, and rebuilding the HTTP client every
// step would throw away connection reuse for no reason. The row id is part of
// the key — twin rows of one pair are different clients. The wrapper is
// rebuilt on every load, so the cache never outlives its config generation.
func (w *sessionModelLLM) clientFor(sel PrimaryModelState) (llm.LLM, error) {
	key := strings.ToLower(strings.TrimSpace(sel.ModelID) + "/" + strings.TrimSpace(sel.Provider) + "/" + strings.TrimSpace(sel.Model) + "/" + strings.TrimSpace(sel.Effort))
	w.mu.Lock()
	defer w.mu.Unlock()
	if client, ok := w.clients[key]; ok && client != nil {
		return client, nil
	}
	client, err := w.build(sel)
	if err != nil {
		return nil, err
	}
	w.clients[key] = client
	return client, nil
}

// injectSessionModelSelection resolves the conversation's stored model choice
// once at turn entry and carries it in the context. A context that already
// carries one (a child inheriting its parent session's) keeps it. A stored
// pair the config no longer offers is an ERROR for this turn — the row is left
// untouched (the user's choice is theirs to change, not ours to rewrite) and
// the message tells them to re-choose with /model; no other model is silently
// adopted. Store read errors and absent rows inject nothing and fail nothing.
func (r *Runner) injectSessionModelSelection(ctx context.Context) (context.Context, error) {
	if r == nil || r.Deps == nil || r.Deps.SessionStore == nil {
		return ctx, nil
	}
	if _, ok := SessionModelSelectionFromContext(ctx); ok {
		return ctx, nil
	}
	sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sid == "" {
		return ctx, nil
	}
	store := r.Deps.SessionStore
	row, hasRow, err := store.SessionModelSelection(ctx, sid)
	if err != nil {
		return ctx, nil
	}
	if hasRow {
		resolved, err := resolveSessionModelRow(r, row)
		if err == nil {
			// The row is what the session runs on, so this turn makes it the
			// agent's most recently used model. A refresh failure only logs:
			// it costs the next new session a staler default, never this
			// turn. Scheduled fires, channel conversations and subagent
			// workers hold no row and never reach here.
			if touchErr := store.TouchSessionModelSelection(ctx, sid); touchErr != nil {
				slog.WarnContext(ctx, "refresh session model row", "session_id", sid, "err", touchErr)
			}
			return WithSessionModelSelection(ctx, resolved), nil
		}
		// The stored pair is gone: this turn fails rather than running on a
		// model the user did not pick. The row stays as written so the choice
		// is recoverable; the log carries no credentials.
		slog.ErrorContext(ctx, "session model no longer configured; the turn is refused",
			"session_id", sid,
			"old_provider", strings.TrimSpace(row.Provider),
			"old_model", strings.TrimSpace(row.Model),
			"hint", "re-select with /model")
		return ctx, fmt.Errorf("the model chosen for this conversation (%s/%s) is no longer configured; choose another with /model",
			strings.TrimSpace(row.Provider), strings.TrimSpace(row.Model))
	}
	// No row. Adopt or write the same model every surface will name.
	sel := RowLessSessionModel(r, store, sid)
	if !sel.Set {
		return ctx, nil
	}
	if _, saveErr := store.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
		ModelID: sel.ModelID, Provider: sel.Provider, Model: sel.Model, Effort: sel.Effort,
	}); saveErr != nil {
		slog.WarnContext(ctx, "persist row-less session model row", "session_id", sid, "err", saveErr)
	}
	return WithSessionModelSelection(ctx, sel), nil
}

// effectiveModelFor names the model this context's conversation runs on: the
// run's carried selection first, then (for callers outside a turn, e.g. an
// explicit /compact) the session's stored row resolved against the live
// config, then the rule a conversation without a row follows — its first turn
// adopts the agent's most recently used model (RowLessSessionModel) — and only
// then the runner's published snapshot, then the config-order fallback an
// unloaded test fixture uses. The row-less step is what keeps a pre-flight
// reading (the image gate, the media protocol, a token budget) on the model the
// turn entry will actually adopt: without it the gate judged the configuration
// default while the turn ran on another model (owner report 2026-11-14).
func (r *Runner) effectiveModelFor(ctx context.Context) (provider, model string) {
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		return sel.Provider, sel.Model
	}
	if r != nil && r.Deps != nil && r.Deps.SessionStore != nil && ctx != nil {
		if sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sid != "" {
			if row, hasRow, err := r.Deps.SessionStore.SessionModelSelection(ctx, sid); err == nil && hasRow {
				if resolved, err := resolveSessionModelRow(r, row); err == nil {
					return resolved.Provider, resolved.Model
				}
			}
			if sel := RowLessSessionModel(r, r.Deps.SessionStore, sid); sel.Set {
				return sel.Provider, sel.Model
			}
		}
	}
	return PrimaryModel(r)
}

// agentModelFor is the model the call in ctx is routed to: the dispatch-time
// override of the subagent making it, else that subagent type's own chain,
// else the conversation's model. It reads exactly what the routing wrappers
// read (subagentModelOverrideLLM, typedSubagentProviderLLM), so a compaction
// sizes itself by the window of the model that will actually receive the
// request.
func (r *Runner) agentModelFor(ctx context.Context) (provider, model string) {
	if !explicitMainThreadQuerySource(QuerySourceFromContext(ctx)) {
		if override, ok := SubagentModelOverrideFromContext(ctx); ok {
			return strings.TrimSpace(override.Provider), strings.TrimSpace(override.Model)
		}
		if _, p, m, _, ok := SubagentOwnModel(r, tool.SubagentTypeFromContext(ctx)); ok {
			return p, m
		}
	}
	return r.effectiveModelFor(ctx)
}

// agentModelRowFor names the configured row the model agentModelFor returns
// comes from, reading the same sources in the same order: the subagent's
// dispatch-time override, else that type's own chain, else the conversation's
// selection — its stored row, else the row the row-less rule adopts.
// Capabilities are read per row (owner 2026-11-10), so the two functions must
// agree; "" means no row is known and a capability lookup falls back to the
// pair.
func (r *Runner) agentModelRowFor(ctx context.Context) string {
	if !explicitMainThreadQuerySource(QuerySourceFromContext(ctx)) {
		if override, ok := SubagentModelOverrideFromContext(ctx); ok {
			return strings.TrimSpace(override.ModelID)
		}
		if modelID, _, _, _, ok := SubagentOwnModel(r, tool.SubagentTypeFromContext(ctx)); ok {
			return strings.TrimSpace(modelID)
		}
	}
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		if id := strings.TrimSpace(sel.ModelID); id != "" {
			return id
		}
	}
	if r != nil && r.Deps != nil && r.Deps.SessionStore != nil && ctx != nil {
		if sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sid != "" {
			if row, hasRow, err := r.Deps.SessionStore.SessionModelSelection(ctx, sid); err == nil && hasRow {
				if resolved, err := resolveSessionModelRow(r, row); err == nil {
					return strings.TrimSpace(resolved.ModelID)
				}
			}
			if sel := RowLessSessionModel(r, r.Deps.SessionStore, sid); sel.Set {
				return strings.TrimSpace(sel.ModelID)
			}
		}
	}
	return ""
}

// modelHitFor is what the call in ctx may do: the catalog's entry for its
// model, with the capabilities of the row it runs on. A dispatch-time override
// carries the capabilities of the row it read live — the row may have been added
// after this turn's configuration was adopted — so that projection is used
// instead of the installed table.
func (r *Runner) modelHitFor(ctx context.Context) (llm.Hit, bool) {
	provider, model := r.agentModelFor(ctx)
	if override, ok := SubagentModelOverrideFromContext(ctx); ok && override.Caps != nil {
		// The row's catalog key wins over the pair: a custom model whose data
		// lives under another provider reads that entry exactly (owner
		// 2026-11-16).
		hit, _ := llm.LookupCatalogFor(provider, model, override.Caps.CatalogKey)
		return llm.OverlayModelOverride(provider, model, hit, *override.Caps), true
	}
	return llm.LookupRow(r.agentModelRowFor(ctx), provider, model)
}

// agentCompactClientFor is the compaction client for the model agentModelFor
// names: the conversation's client on the main thread, and the client the
// subagent's own requests run on otherwise — built the way the routing
// wrappers build theirs. It serves the compaction paths that have no "send it
// as the conversation would" summarizer: a reactive compaction after the
// provider refused the request as too long, and a remote compaction.
func (r *Runner) agentCompactClientFor(ctx context.Context) llm.LLM {
	if !explicitMainThreadQuerySource(QuerySourceFromContext(ctx)) {
		if override, ok := SubagentModelOverrideFromContext(ctx); ok {
			var client llm.LLM
			var err error
			if override.Entry != nil {
				client, err = modelClientFromEntry(*override.Entry, override.Effort)
			} else {
				client, err = ConfiguredModelClientWithEffort(r.Config(), r.activeAgentNameForModel(), override.ModelID, override.Provider, override.Model, override.Effort)
			}
			if err != nil {
				slog.WarnContext(ctx, "build subagent compaction client", "err", err)
				return nil
			}
			return client
		}
		if subtype := strings.TrimSpace(tool.SubagentTypeFromContext(ctx)); subtype != "" {
			if modelID, provider, model, effort, ok := SubagentOwnModel(r, subtype); ok {
				client, err := ConfiguredModelClientWithEffort(r.Config(), subtype, modelID, provider, model, effort)
				if err != nil {
					slog.WarnContext(ctx, "build typed subagent compaction client", "type", subtype, "err", err)
					return nil
				}
				return client
			}
		}
	}
	return r.sessionClientFor(ctx)
}

// sessionClientFor builds the client this context's conversation should run
// on, mirroring effectiveModelFor's resolution order. It serves the explicit
// compaction path, which runs outside a turn's context.
func (r *Runner) sessionClientFor(ctx context.Context) llm.LLM {
	if sel, ok := SessionModelSelectionFromContext(ctx); ok {
		if client, err := r.sessionModelClient(sel); err == nil {
			return client
		}
	}
	if r != nil && r.Deps != nil && r.Deps.SessionStore != nil && ctx != nil {
		if sid := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)); sid != "" {
			if row, hasRow, err := r.Deps.SessionStore.SessionModelSelection(ctx, sid); err == nil && hasRow {
				if resolved, err := resolveSessionModelRow(r, row); err == nil {
					if client, err := r.sessionModelClient(resolved); err == nil {
						return client
					}
				}
			}
		}
	}
	return r.effectivePrimaryClient()
}

// ConfiguredDefaultSelection is the model a fresh Load would adopt from the
// live configuration right now: the agent's first resolved provider entry
// with its configured effort. It reads, and only reads — no snapshot is
// published, no runtime is rebuilt. A surface whose runner was loaded before
// the file last changed (the terminal's base runner, built at startup) answers
// "what would a runner built now run on" with this, not with its own pin.
// ConfiguredDefaultSelection is also the engine's fallback for a session with
// no stored row that has already run (RowLessSessionModel), so every surface,
// the turn entry and this reading name one model for such a session: the
// live configuration's default, never a runner's pin.
func ConfiguredDefaultSelection(r *Runner) (PrimaryModelState, error) {
	if r == nil || r.Config() == nil {
		return PrimaryModelState{}, fmt.Errorf("resolve the configured default: runner has no configuration")
	}
	entry, err := resolveAgentProvider(r.Config(), r.activeAgentNameForModel(), modelSelector{})
	if err != nil {
		return PrimaryModelState{}, err
	}
	return PrimaryModelState{
		ModelID:         strings.TrimSpace(entry.ID),
		Provider:        strings.TrimSpace(entry.Provider),
		Model:           strings.TrimSpace(entry.Model),
		Effort:          appcfg.ReasoningEffort(entry.Params),
		Set:             true,
		CatalogProvider: entry.CatalogProvider,
	}, nil
}

// sessionModelRowState is the row half of PrimaryModelStateForSession: the
// session's own stored choice, resolved against the live config. ok is false
// when there is no row, or a row the config no longer offers — the caller
// decides what answers instead.
func sessionModelRowState(r *Runner, store *state.SessionStore, sessionID string) (PrimaryModelState, bool) {
	if r == nil || store == nil {
		return PrimaryModelState{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return PrimaryModelState{}, false
	}
	row, hasRow, err := store.SessionModelSelection(context.Background(), sid)
	if err != nil || !hasRow {
		return PrimaryModelState{}, false
	}
	resolved, err := resolveSessionModelRow(r, row)
	if err != nil {
		return PrimaryModelState{}, false
	}
	return resolved, true
}

// PrimaryModelStateForSession is the full answer to "what does this
// conversation run on": its own stored row resolved against the live config,
// else the rule a row-less session follows (RowLessSessionModel), else the
// runner's published selection.
func PrimaryModelStateForSession(r *Runner, store *state.SessionStore, sessionID string) PrimaryModelState {
	if resolved, ok := sessionModelRowState(r, store, sessionID); ok {
		return resolved
	}
	if sel := RowLessSessionModel(r, store, sessionID); sel.Set {
		return sel
	}
	return PrimaryModelSelection(r)
}

// PrimaryModelForSession names the model one conversation runs on, resolving
// its stored choice against the runner's live config before falling back to
// the runner's published selection. It is the exported resolution for
// surface-held closures that know a session id but hold no context; callers
// that also draw the effort read PrimaryModelStateForSession.
func PrimaryModelForSession(r *Runner, store *state.SessionStore, sessionID string) (string, string) {
	sel := PrimaryModelStateForSession(r, store, sessionID)
	return sel.Provider, sel.Model
}

// AgentModel names the model one agent of a conversation runs on, and the
// reasoning effort its configuration gives that model, the way the runtime
// routes its calls. subagent is nil for the primary agent. A subagent
// dispatched with a model override runs on it; a typed subagent with a global
// model row of its own (agents.subagent_models) runs on it; the primary agent, a
// fork and a typed subagent without a row run on the conversation's model.
func AgentModel(r *Runner, conversationSessionID string, subagent *agent.HistoryEntry) (provider, model, effort string) {
	if subagent != nil && strings.TrimSpace(subagent.Model) != "" {
		provider = strings.TrimSpace(subagent.ModelProvider)
		model = strings.TrimSpace(subagent.Model)
		// An effort the record carries is what that run was pinned to, at
		// dispatch time or by the primary agent's own subagent configuration.
		effort = strings.TrimSpace(subagent.ReasoningEffort)
		if r != nil && effort == "" {
			// Otherwise it comes from the provider entry that model resolves
			// to — the same entry ConfiguredModelClientWithEffort builds the
			// client from, so the footer states what the run actually uses.
			if entry, err := resolveAgentProvider(r.Config(), r.activeAgentNameForModel(), modelSelector{provider: provider, model: model}); err == nil {
				effort = reasoningEffortFromParams(entry.Params)
			}
		}
		return provider, model, effort
	}
	if subagent != nil {
		if _, p, m, e, ok := SubagentOwnModel(r, subagent.AgentType); ok {
			return p, m, e
		}
	}
	var store *state.SessionStore
	if r != nil && r.Deps != nil {
		store = r.Deps.SessionStore
	}
	// One source for all three facts: the effort has to belong to the model
	// this call names. The runner's published snapshot is not that source —
	// a terminal that entered an existing session never activated its model,
	// and the gateway never does, so the snapshot answers for whichever entry
	// the runtime was built with.
	sel := PrimaryModelStateForSession(r, store, conversationSessionID)
	return sel.Provider, sel.Model, sel.Effort
}

// AgentModelRow names the configured row AgentModel's answer comes from: the
// record's own row for a subagent, and the conversation's selection for the
// primary agent. "" means no row is known (a hand-built configuration), and
// capability lookups then fall back to the pair.
func AgentModelRow(r *Runner, conversationSessionID string, subagent *agent.HistoryEntry) string {
	if subagent != nil {
		if id := strings.TrimSpace(subagent.ModelID); id != "" {
			return id
		}
		if modelID, _, _, _, ok := SubagentOwnModel(r, subagent.AgentType); ok {
			return strings.TrimSpace(modelID)
		}
	}
	var store *state.SessionStore
	if r != nil && r.Deps != nil {
		store = r.Deps.SessionStore
	}
	return strings.TrimSpace(PrimaryModelStateForSession(r, store, conversationSessionID).ModelID)
}

// AgentModelCatalogProvider is the provider whose data describes the row
// AgentModelRow names — what a surface names a custom row by instead of the
// custom placeholder (owner 2026-12-14). "" when no row is known or the row
// names none: the row is then named by its own provider, as before. It is read
// off the configured row by its id, so it answers for a subagent the same way
// it does for the primary agent.
func AgentModelCatalogProvider(r *Runner, conversationSessionID string, subagent *agent.HistoryEntry) string {
	// Checked before AgentModelRow: that reading resolves the session's row
	// through the runner, which a caller without one must not be sent through.
	if r == nil || r.Config() == nil {
		return ""
	}
	return r.catalogProviderForRow(AgentModelRow(r, conversationSessionID, subagent))
}

// catalogProviderForRow is the provider whose data describes the configured
// row rowID, "" when no row is known or the row names none. Every surface that
// knows a row id and not the row itself (an event payload, a footer) reads the
// display provider through here, so they cannot each invent the lookup.
func (r *Runner) catalogProviderForRow(rowID string) string {
	rowID = strings.TrimSpace(rowID)
	if rowID == "" || r == nil || r.Config() == nil {
		return ""
	}
	entry, ok := appcfg.ResolveModelRef(r.Config(), r.activeAgentNameForModel(), rowID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(entry.CatalogProvider)
}

// occupancyCacheCap bounds the readings one process remembers. It is the same
// order as the compaction run guard's own cap; a dropped entry only costs that
// session one more read.
const occupancyCacheCap = 64

// occupancyEntry pins the store it was read from. The cache is keyed by the
// store's address, and an address is only a stable identity while something
// still refers to the store — without the pin, a freed store's address could be
// handed to the next one and serve it the previous store's reading.
type occupancyEntry struct {
	store *state.SessionStore
	usage int
}

// occupancyCache is package-level on purpose (plan 452): ContextOccupancy is a
// package function and most of its callers — the terminal's /context and
// /status, the footer repaint seam, the gateway's slash handlers — hold no
// Runner, so a per-Runner cache would have had to change those surfaces'
// interfaces to be reachable at all.
type occupancyCache struct {
	mu      sync.Mutex
	entries map[string]occupancyEntry
	order   *list.List
	elems   map[string]*list.Element
}

var contextOccupancyCache = &occupancyCache{
	entries: map[string]occupancyEntry{},
	order:   list.New(),
	elems:   map[string]*list.Element{},
}

// occupancyCacheKey names one reading: the store it came from, the session, the
// newest transcript row id at the time, and the estimator that counted it. The
// estimator joins the key because two agents can measure one worker session on
// different models.
func occupancyCacheKey(store *state.SessionStore, sessionID string, latestRowID int64, estimator string) string {
	return fmt.Sprintf("%p\x00%s\x00%d\x00%s", store, sessionID, latestRowID, estimator)
}

func (c *occupancyCache) get(key string) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return 0, false
	}
	c.order.MoveToFront(c.elems[key])
	return entry.usage, true
}

func (c *occupancyCache) set(key string, store *state.SessionStore, usage int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.elems[key]; ok {
		c.entries[key] = occupancyEntry{store: store, usage: usage}
		c.order.MoveToFront(el)
		return
	}
	c.elems[key] = c.order.PushFront(key)
	c.entries[key] = occupancyEntry{store: store, usage: usage}
	for c.order.Len() > occupancyCacheCap {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		evicted := oldest.Value.(string)
		delete(c.entries, evicted)
		delete(c.elems, evicted)
	}
}

// ContextOccupancy is how much of the context window a session fills right
// now: the prompt the provider last measured plus a local estimate of every row
// appended after it. It is the same function and the same row limit the
// pre-turn checkpoint decides on, so /context, /status and the footer cannot
// disagree with it, and a checkpoint's replacement rows — which carry no usage
// of their own — no longer read as an empty context (plan 452).
//
// e is the estimator of the model that session runs on: the count has to be in
// the unit its own compaction decision uses.
//
// The reading is cached per (store, session, newest row id, estimator). The
// footer repaints this on every response and /status on every open, and reading
// and estimating a long history costs tens of milliseconds; row ids are
// monotonic and the transcript is append-only, so a newest row id that has not
// moved is the one condition under which the answer cannot have changed.
func ContextOccupancy(ctx context.Context, store *state.SessionStore, sessionID string, e llm.Estimator) (int, bool) {
	if store == nil {
		return 0, false
	}
	// The newest visible transcript row is the invalidation point: row ids are
	// monotonic and the transcript is append-only, so a row id that has not
	// moved means the reading cannot have changed.
	latestRowID, err := store.LastTranscriptRowID(ctx, sessionID)
	if err != nil {
		return 0, false
	}
	key := occupancyCacheKey(store, sessionID, latestRowID, e.Name())
	if usage, ok := contextOccupancyCache.get(key); ok {
		return usage, true
	}
	turns, err := store.ListRecentMessages(ctx, sessionID, 5000)
	if err != nil {
		return 0, false
	}
	usage := state.TokenCountWithEstimationFor(turns, e)
	contextOccupancyCache.set(key, store, usage)
	return usage, true
}

// ContextBudget is the context gauge of one agent of a conversation holding
// usage tokens: the window of the model that agent runs on, and how much of
// it is left before auto-compaction. subagent is nil for the primary agent.
// Usage 0 is a fresh context, which shows the whole window.
func ContextBudget(r *Runner, conversationSessionID string, subagent *agent.HistoryEntry, usage int) (event.TokenBudgetUpdatedPayload, bool) {
	provider, model, _ := AgentModel(r, conversationSessionID, subagent)
	rowID := AgentModelRow(r, conversationSessionID, subagent)
	limits, _ := llm.LookupRow(rowID, provider, model)
	var cfg *appcfg.Root
	if r != nil {
		cfg = r.Config()
	}
	payload, ok := contextBudgetPayload(usage, rowID, provider, model, limits, cfg)
	if !ok {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	if subagent != nil {
		payload.AgentID = agent.RosterKey(subagent.TaskID, subagent.AgentType)
	}
	return payload, true
}

// CallingAgentContextBudget is the same gauge for the agent making the call in
// ctx: the subagent whose worker session the context is bound to, else the
// primary agent. It takes its model from agentModelFor — the resolution the
// routing wrappers and that agent's own compaction read — so a subagent
// measures against its dispatch-time model rather than the conversation's.
// Usage 0 is a fresh context, which shows the whole window. ok is false when
// there is nothing to measure: no store, no bound session, no reading.
func CallingAgentContextBudget(r *Runner, ctx context.Context) (event.TokenBudgetUpdatedPayload, bool) {
	if r == nil || r.SessionStore == nil || ctx == nil {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sessionID == "" {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	provider, model := r.agentModelFor(ctx)
	usage, ok := ContextOccupancy(ctx, r.SessionStore, sessionID, llm.EstimatorFor(provider, model))
	if !ok {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	limits, _ := r.modelHitFor(ctx)
	return contextBudgetPayload(usage, r.agentModelRowFor(ctx), provider, model, limits, r.Config())
}

// contextBudgetPayload computes one agent's gauge from its measured usage and
// reports it unless the calculation itself produced nothing to show — the same
// condition the surface footers used before the computation moved here.
//
// The window is the one resolution every compaction threshold reads
// (state.ResolveEffectiveWindow), so the gauge's denominator is the one the
// pre-turn and mid-turn checkpoints fire at (plan 452).
func contextBudgetPayload(usage int, rowID, provider, model string, limits llm.Hit, cfg *appcfg.Root) (event.TokenBudgetUpdatedPayload, bool) {
	opts := CompactBudgetOptions(cfg)
	opts.EffectiveWindow = state.ResolveEffectiveWindow(rowID, provider, model, limits, opts.FallbackContextTokens)
	budget := state.CalculateTokenBudgetWithOptions(usage, model, limits, opts)
	if usage > 0 {
		if budget.PercentLeft <= 0 && budget.TokenUsage <= 0 {
			return event.TokenBudgetUpdatedPayload{}, false
		}
	} else if budget.ContextWindow <= 0 {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	return event.TokenBudgetUpdatedPayload{
		Model:                budget.Model,
		TokenUsage:           budget.TokenUsage,
		PercentLeft:          budget.PercentLeft,
		ContextWindow:        budget.ContextWindow,
		EffectiveWindow:      budget.EffectiveContextWindow,
		AutoCompactThreshold: budget.AutoCompactThreshold,
	}, true
}

// PublishContextBudget files the conversation's measured context budget at a
// turn's end — one record per turn, the primary agent's twin of a subagent's
// execution-end gauge. The engine owns the write: every surface reads the same
// row (a reload's context figure) and the same broadcast (the footer's final
// refresh); none of them files its own. It returns false when there is nothing
// measured to say.
func PublishContextBudget(r *Runner, runID, sessionID string) bool {
	if r == nil || r.SessionStore == nil {
		return false
	}
	// The estimator is the one the gauge below is sized by, so the count is in
	// the unit its own budget divides by.
	provider, model, _ := AgentModel(r, sessionID, nil)
	usage, ok := ContextOccupancy(context.Background(), r.SessionStore, sessionID, llm.EstimatorFor(provider, model))
	if !ok || usage <= 0 {
		return false
	}
	payload, ok := ContextBudget(r, sessionID, nil, usage)
	if !ok {
		return false
	}
	publishEvent(context.Background(), r.Events, runID, sessionID, event.CompactEventBudgetUpdated, payload)
	return true
}

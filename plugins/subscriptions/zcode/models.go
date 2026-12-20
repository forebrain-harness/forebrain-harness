// models.go resolves what models the account may use and what each of them
// is.
//
// ZCode does not ask an Anthropic-shaped /models endpoint: it asks the client
// configuration where the provider's rule document lives, downloads that
// document, and applies its rules in a fixed order. The order is the whole
// point — a rule that comes later overlays the one before it, so the same
// document answers differently depending on where a rule sits.
//
// The document is two rule families under one config. The provider's own rule
// names the account, the models it offers and the endpoint they answer on;
// the model's rules state what each model is.
package zcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// configTimeout bounds the client configuration read and the provider
// document download.
const configTimeout = 20 * time.Second

// bigModelAccountProvider is the provider rule the BigModel personal GLM
// Coding Plan is published under.
const bigModelAccountProvider = "account:bigmodel-individual-coding-plan"

// startPlanAccountProvider is the provider rule the BigModel Start Plan is
// published under.
//
// It is a second plan on the same account with its own models and its own
// endpoint, so it is a second provider rule in the same document — not a
// second plan inside the coding plan's rule.
const startPlanAccountProvider = "account:bigmodel-start-plan"

// errUnreadableRule says a rule's expression is not one this build reads.
//
// The rule is rejected: it applies to no model, and it is never read as
// "matches everything". A document that carries one such rule is otherwise
// resolved — one rule this build cannot read is not a reason to throw away
// a document it can.
var errUnreadableRule = errors.New("zcode: the rule expression is not one this build reads")

// zcodeResolution is what one provider document resolved to.
type zcodeResolution struct {
	// Models are the effective rows, in the order the provider lists them.
	Models []zcodeModel
	// RejectedRules name the rules this build could not read, so the
	// rejection is not silent.
	RejectedRules []string
}

// zcodeModel is one model's effective metadata.
//
// The optional booleans are pointers: a model the vendor said nothing about
// is not a model the vendor said "no" to, and a surface has to be able to
// tell those two apart.
type zcodeModel struct {
	// ID is the wire id the vendor answers for.
	ID string
	// ContextWindow is how many tokens the model takes.
	ContextWindow int64
	// MaxOutputTokens is how many tokens it answers with.
	MaxOutputTokens int64
	// Efforts are the thinking levels it offers, in wire order and without
	// "none": turning thinking off is not a level.
	Efforts []string
	// DefaultEffort is the level the vendor marks as its default: the last
	// of the levels it lists.
	DefaultEffort string
	// Modalities are the kinds of input it takes, each with an explicit
	// answer. Text is not among them: every model the account offers takes
	// text, and the shared set tracks only the kinds a model may or may not
	// take.
	Modalities llm.Modalities
	// SupportsToolCall says whether it calls tools.
	SupportsToolCall *bool
	// SupportsNativeWebSearch says whether it searches the web itself.
	SupportsNativeWebSearch *bool
	// SupportsMidConversationSystem says whether it takes a system message
	// in the middle of a conversation.
	SupportsMidConversationSystem *bool
	// SupportsJSONSchemaOutput says whether it answers in a JSON schema.
	SupportsJSONSchemaOutput *bool
	// FromStaticList marks a model the shipped table names instead of the
	// vendor's own listing.
	FromStaticList bool
}

// zcodeProviderDocument is the provider document ZCode publishes.
//
// Every rule states what it applies to beside the facts it states: a
// provider rule names its provider and carries the provider's models, and a
// model rule names the models it applies to and carries what it says about
// them.
type zcodeProviderDocument struct {
	// SchemaVersion and Revision are the document's own version.
	SchemaVersion int `json:"schemaVersion"`
	Revision      int `json:"revision"`
	Config        struct {
		ProviderConfigRules struct {
			// TemplateRules are the templates a provider may borrow.
			TemplateRules []zcodeProviderRule `json:"templateRules"`
			// ProviderRules are the providers themselves.
			ProviderRules []zcodeProviderRule `json:"providerRules"`
		} `json:"providerConfigRules"`
		ModelConfigRules struct {
			ModelRules                []zcodeModelRule `json:"modelRules"`
			ModelAPIRules             []zcodeModelRule `json:"modelApiRules"`
			ProviderSiteRules         []zcodeModelRule `json:"providerSiteRules"`
			TemplateModelRules        []zcodeModelRule `json:"templateModelRules"`
			BuiltinProviderModelRules []zcodeModelRule `json:"builtinProviderModelRules"`
		} `json:"modelConfigRules"`
	} `json:"config"`
}

// zcodeProviderRule is one provider's own rule.
type zcodeProviderRule struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	// TemplateID is the template the provider borrows its models from. The
	// account provider has none: it names its own models.
	TemplateID string `json:"templateId,omitempty"`
	Config     struct {
		Group string `json:"group"`
		// BuiltinModelIDs are the models the provider offers.
		BuiltinModelIDs []string `json:"builtinModelIds"`
		Access          struct {
			Type        string `json:"type"`
			Mode        string `json:"mode"`
			AccountType string `json:"accountType"`
		} `json:"access"`
		// API is the endpoint the provider's models answer on.
		API struct {
			Type    string `json:"type"`
			BaseURL string `json:"baseUrl"`
		} `json:"api"`
	} `json:"config"`
}

// zcodeModelRule is one overlay rule.
type zcodeModelRule struct {
	// ModelMatch is a full, case-insensitive expression over the model id.
	ModelMatch string `json:"modelMatch,omitempty"`
	// APITypeMatch is the api type the rule applies to.
	APITypeMatch string `json:"apiTypeMatch,omitempty"`
	// BaseURLMatch is a full, case-insensitive expression over the site's
	// address.
	BaseURLMatch string `json:"baseUrlMatch,omitempty"`
	// ProviderID is the provider the rule applies to.
	ProviderID string `json:"providerId,omitempty"`
	// ModelID is the exact model the rule applies to.
	ModelID string `json:"modelId,omitempty"`
	// TemplateID is the template the rule applies to.
	TemplateID string `json:"templateId,omitempty"`
	// Config is what the rule states.
	Config zcodeRuleConfig `json:"config"`
}

// zcodeRuleConfig is what a rule states about a model.
type zcodeRuleConfig struct {
	// Enabled absent means enabled; an explicit false removes the model.
	Enabled     *bool            `json:"enabled,omitempty"`
	Properties  zcodeProperties  `json:"properties"`
	OptionSpecs zcodeOptionSpecs `json:"optionSpecs"`
}

// zcodeProperties are the facts a rule states about a model.
type zcodeProperties struct {
	ContextWindow *int64            `json:"contextWindow,omitempty"`
	InputFormat   *zcodeInputFormat `json:"inputFormat,omitempty"`
	// OutputFormat is not read: the record holds no output modality, and a
	// model that answers text is what every model of this plan does.
	SupportsToolCall              *bool `json:"supportsToolCall,omitempty"`
	SupportsJsonSchemaOutput      *bool `json:"supportsJsonSchemaOutput,omitempty"`
	SupportsNativeWebSearch       *bool `json:"supportsNativeWebSearch,omitempty"`
	SupportsMidConversationSystem *bool `json:"supportsMidConversationSystem,omitempty"`
}

// zcodeInputFormat is the kinds of input a rule states.
type zcodeInputFormat struct {
	SupportsImage *bool `json:"supportsImage,omitempty"`
	SupportsVideo *bool `json:"supportsVideo,omitempty"`
	SupportsAudio *bool `json:"supportsAudio,omitempty"`
	SupportsPdf   *bool `json:"supportsPdf,omitempty"`
}

// zcodeOptionSpecs are the options a rule states.
//
// The map strings are ZCode's own request-body templates — how the option
// reaches the wire — and not metadata: they are not read.
type zcodeOptionSpecs struct {
	ReasoningLevel  *zcodeReasoningLevel  `json:"reasoningLevel,omitempty"`
	MaxOutputTokens *zcodeMaxOutputTokens `json:"maxOutputTokens,omitempty"`
}

// zcodeReasoningLevel is the thinking levels a rule states, in order.
type zcodeReasoningLevel struct {
	Values []string `json:"values,omitempty"`
}

// zcodeMaxOutputTokens is the output cap a rule states.
type zcodeMaxOutputTokens struct {
	Max *int64 `json:"max,omitempty"`
}

// resolveModels applies the document's rules to the models the account's
// provider offers.
//
// It is the BigModel personal GLM Coding Plan's own resolution; the Start
// Plan is the same document read for another provider rule.
func resolveModels(document zcodeProviderDocument) (zcodeResolution, error) {
	return resolveModelsFor(document, bigModelAccountProvider)
}

// resolveModelsFor applies the document's rules to the models one account
// provider offers.
//
// The families are applied in a fixed order, and each rule overlays only what
// it states:
//
//  1. the model's own rules,
//  2. the model's api-type rules,
//  3. the provider site's rules,
//  4. the template's rules, and only when the provider borrows a template,
//  5. the built-in provider's rules for an exact model.
//
// A rule whose expression the Go regexp engine does not accept rejects the
// whole document: reading it as "matches everything" would change what the
// model is, and a document this build cannot read is one this build does not
// answer from.
func resolveModelsFor(document zcodeProviderDocument, providerID string) (zcodeResolution, error) {
	resolution := zcodeResolution{}
	provider, ok := providerRule(document, providerID)
	if !ok {
		return resolution, fmt.Errorf("%w: the document names no account provider", ErrMalformedResponse)
	}
	endpoint := zcodeEndpoint{
		providerID: provider.ProviderID,
		apiType:    provider.Config.API.Type,
		baseURL:    provider.Config.API.BaseURL,
	}
	resolution.Models = make([]zcodeModel, 0, len(provider.Config.BuiltinModelIDs))
	for _, raw := range provider.Config.BuiltinModelIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		model := zcodeModel{ID: id}
		enabled := true
		for _, rule := range document.Config.ModelConfigRules.ModelRules {
			matched, err := rule.matchesModel(id, endpoint)
			if err != nil {
				if _, fatal := resolution.reject(err, rule); fatal {
					return resolution, err
				}
				continue
			}
			if matched {
				rule.apply(&model, &enabled)
			}
		}
		for _, rule := range document.Config.ModelConfigRules.ModelAPIRules {
			matched, err := rule.matchesModelAPI(id, endpoint)
			if err != nil {
				if _, fatal := resolution.reject(err, rule); fatal {
					return resolution, err
				}
				continue
			}
			if matched {
				rule.apply(&model, &enabled)
			}
		}
		for _, rule := range document.Config.ModelConfigRules.ProviderSiteRules {
			matched, err := rule.matchesSite(id, endpoint)
			if err != nil {
				if _, fatal := resolution.reject(err, rule); fatal {
					return resolution, err
				}
				continue
			}
			if matched {
				rule.apply(&model, &enabled)
			}
		}
		// The template's rules only apply to a template the provider
		// borrows: the account provider names its own models, and a rule
		// must not invent a template for it.
		if provider.TemplateID != "" {
			for _, rule := range document.Config.ModelConfigRules.TemplateModelRules {
				matched, err := rule.matchesTemplate(provider.TemplateID, id)
				if err != nil {
					if _, fatal := resolution.reject(err, rule); fatal {
						return resolution, err
					}
					continue
				}
				if matched {
					rule.apply(&model, &enabled)
				}
			}
		}
		for _, rule := range document.Config.ModelConfigRules.BuiltinProviderModelRules {
			matched, err := rule.matchesBuiltin(endpoint, id)
			if err != nil {
				if _, fatal := resolution.reject(err, rule); fatal {
					return resolution, err
				}
				continue
			}
			if matched {
				rule.apply(&model, &enabled)
			}
		}
		if !enabled {
			// A model the document disables is not a model.
			continue
		}
		resolution.Models = append(resolution.Models, model)
	}
	return resolution, nil
}

// reject records a rule this build could not read.
//
// The rule does not apply to any model: it is never read as "matches
// everything". The rejection is recorded so it is not silent, and it does
// not stop the rest of the document from resolving.
func (r *zcodeResolution) reject(err error, rule zcodeModelRule) (string, bool) {
	if !errors.Is(err, errUnreadableRule) {
		return "", true
	}
	name := rule.ModelMatch
	if name == "" {
		name = rule.APITypeMatch
	}
	if name == "" {
		name = rule.BaseURLMatch
	}
	for _, rejected := range r.RejectedRules {
		if rejected == name {
			return name, false
		}
	}
	r.RejectedRules = append(r.RejectedRules, name)
	return name, false
}

// accountProviderRule answers the account provider's own rule.
//
// The account provider is named exactly; a document that publishes it under
// another prefix is still read, because the models are the ones the account
// holds either way.
func accountProviderRule(document zcodeProviderDocument) (zcodeProviderRule, bool) {
	return providerRule(document, bigModelAccountProvider)
}

// providerRule answers one named provider's own rule.
//
// The document publishes several account providers — the individual coding
// plan, the team coding plan, the Start Plan and the rest — and each is read
// by its own id. A provider named exactly wins; one the document publishes
// under another prefix is still read, because the models are the ones the
// account holds either way.
func providerRule(document zcodeProviderDocument, providerID string) (zcodeProviderRule, bool) {
	rules := document.Config.ProviderConfigRules.ProviderRules
	for _, rule := range rules {
		if strings.EqualFold(rule.ProviderID, providerID) {
			return rule, true
		}
	}
	for _, rule := range rules {
		if strings.HasSuffix(strings.ToLower(rule.ProviderID), strings.ToLower(providerID)) {
			return rule, true
		}
	}
	return zcodeProviderRule{}, false
}

// apply overlays the rule's facts onto a model.
//
// A scalar is replaced, an array is replaced, and the nested modality object
// is merged one kind at a time: a kind the rule says nothing about keeps
// the answer it had.
func (r zcodeModelRule) apply(model *zcodeModel, enabled *bool) {
	if r.Config.Enabled != nil {
		*enabled = *r.Config.Enabled
	}
	properties := r.Config.Properties
	if properties.ContextWindow != nil {
		model.ContextWindow = *properties.ContextWindow
	}
	if properties.InputFormat != nil {
		for kind, answer := range map[llm.Modality]*bool{
			llm.ModalityImage: properties.InputFormat.SupportsImage,
			llm.ModalityVideo: properties.InputFormat.SupportsVideo,
			llm.ModalityAudio: properties.InputFormat.SupportsAudio,
			llm.ModalityPDF:   properties.InputFormat.SupportsPdf,
		} {
			if answer == nil {
				continue
			}
			if model.Modalities == nil {
				model.Modalities = llm.Modalities{}
			}
			model.Modalities[kind] = *answer
		}
	}
	if properties.SupportsToolCall != nil {
		model.SupportsToolCall = properties.SupportsToolCall
	}
	if properties.SupportsJsonSchemaOutput != nil {
		model.SupportsJSONSchemaOutput = properties.SupportsJsonSchemaOutput
	}
	if properties.SupportsNativeWebSearch != nil {
		model.SupportsNativeWebSearch = properties.SupportsNativeWebSearch
	}
	if properties.SupportsMidConversationSystem != nil {
		model.SupportsMidConversationSystem = properties.SupportsMidConversationSystem
	}
	specs := r.Config.OptionSpecs
	if specs.ReasoningLevel != nil && len(specs.ReasoningLevel.Values) > 0 {
		model.Efforts = append([]string(nil), specs.ReasoningLevel.Values...)
		// The vendor marks the last of the levels it lists as the default.
		model.DefaultEffort = specs.ReasoningLevel.Values[len(specs.ReasoningLevel.Values)-1]
	}
	if specs.MaxOutputTokens != nil && specs.MaxOutputTokens.Max != nil {
		model.MaxOutputTokens = *specs.MaxOutputTokens.Max
	}
}

// zcodeEndpoint is the endpoint a provider's models answer on.
type zcodeEndpoint struct {
	providerID string
	apiType    string
	baseURL    string
}

// matchesModel answers whether a model rule applies to the model.
//
// A rule that names no model applies to every model.
func (r zcodeModelRule) matchesModel(id string, endpoint zcodeEndpoint) (bool, error) {
	if r.ModelMatch == "" {
		return true, nil
	}
	return fullMatch(r.ModelMatch, id)
}

// matchesModelAPI answers whether an api-type rule applies to the model.
//
// Both matchers must hold: the rule names a model and an api type.
func (r zcodeModelRule) matchesModelAPI(id string, endpoint zcodeEndpoint) (bool, error) {
	if r.APITypeMatch != "" && !strings.EqualFold(r.APITypeMatch, endpoint.apiType) {
		return false, nil
	}
	return r.matchesModel(id, endpoint)
}

// matchesSite answers whether a provider-site rule applies to the model.
//
// The site is matched against the normalized address, so a rule's expression
// and the endpoint's address compare the same way.
func (r zcodeModelRule) matchesSite(id string, endpoint zcodeEndpoint) (bool, error) {
	if r.APITypeMatch != "" && !strings.EqualFold(r.APITypeMatch, endpoint.apiType) {
		return false, nil
	}
	if r.BaseURLMatch != "" {
		matched, err := fullMatch(r.BaseURLMatch, normalizeBaseURL(endpoint.baseURL))
		if err != nil {
			return false, err
		}
		if !matched {
			return false, nil
		}
	}
	if r.ModelMatch == "" {
		return true, nil
	}
	return fullMatch(r.ModelMatch, id)
}

// matchesTemplate answers whether a template rule applies to the model.
//
// The template is named exactly and the model is named exactly, or not at
// all.
func (r zcodeModelRule) matchesTemplate(template, id string) (bool, error) {
	if r.TemplateID == "" || !strings.EqualFold(r.TemplateID, template) {
		return false, nil
	}
	if r.ModelID != "" && !strings.EqualFold(r.ModelID, id) {
		return false, nil
	}
	return true, nil
}

// matchesBuiltin answers whether a built-in provider rule applies.
//
// The provider and the model are named exactly: this family is the last
// word about one provider's one model.
func (r zcodeModelRule) matchesBuiltin(endpoint zcodeEndpoint, id string) (bool, error) {
	if r.ProviderID != "" && !strings.EqualFold(r.ProviderID, endpoint.providerID) {
		return false, nil
	}
	if r.ModelID != "" && !strings.EqualFold(r.ModelID, id) {
		return false, nil
	}
	return true, nil
}

// fullMatch answers whether an expression matches a value whole.
//
// The match is full and case-insensitive: an expression that only matches a
// prefix of a model id would apply to a model it was never written about.
func fullMatch(expression, value string) (bool, error) {
	compiled, err := regexp.Compile("(?i)^" + expression + "$")
	if err != nil {
		return false, fmt.Errorf("%w: %q", errUnreadableRule, expression)
	}
	return compiled.MatchString(value), nil
}

// normalizeBaseURL is the address a rule's expression compares against.
//
// ZCode strips the trailing slashes and keeps the query and the fragment:
// the address a rule was written about is the one the endpoint answers on.
func normalizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimRight(trimmed, "/")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String()
}

// clientPlatform is the platform the client configuration names.
//
// It is a mapping of its own: the configuration endpoint answers a different
// question than the transport's platform header does, and reusing that
// mapping would name a platform the endpoint does not know.
func clientPlatform(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "darwin-aarch64"
	case "darwin/amd64":
		return "darwin-x86_64"
	case "linux/amd64":
		return "linux-x86_64"
	case "linux/arm64":
		return "linux-aarch64"
	case "windows/amd64":
		return "windows-x86_64"
	case "windows/arm64":
		return "windows-aarch64"
	}
	return goos + "-" + goarch
}

// zcodeClientConfig is the client configuration answer: where the provider's
// rule document lives.
type zcodeClientConfig struct {
	Code json.RawMessage `json:"code"`
	Data struct {
		Configs struct {
			BuiltinProviderConfigJSON string `json:"builtin_provider_config_json"`
		} `json:"configs"`
	} `json:"data"`
}

// fetchReleaseURL asks the client configuration where the provider's rule
// document lives.
//
// The ZCode token goes in raw: the endpoint reads it as the credential
// itself, not as a Bearer credential.
func fetchReleaseURL(ctx context.Context, jwt string) (string, error) {
	endpoint := fmt.Sprintf("%s/api/v1/client/configs?app_version=%s&platform=%s",
		zcodeBaseURL, protocolVersion, clientPlatform(runtime.GOOS, runtime.GOARCH))
	header := http.Header{}
	header.Set("Authorization", jwt)
	status, payload, err := doZCode(ctx, configTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            endpoint,
		header:         header,
		credentialHost: hostOf(zcodeBaseURL),
		limit:          configBodyLimit,
	})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return "", fmt.Errorf("%w: the client configuration could not be read", ErrVendorTransient)
		}
		return "", fmt.Errorf("%w: the client configuration could not be read", ErrLoginRejected)
	}
	var config zcodeClientConfig
	if err := json.Unmarshal(payload, &config); err != nil {
		return "", fmt.Errorf("%w: the client configuration is not the answer this build reads", ErrMalformedResponse)
	}
	if code := envelopeCodeOf(config.Code, true); code.present && (!code.acceptable || code.value != 0) {
		return "", fmt.Errorf("%w: the client configuration was refused (code %d)", ErrLoginRejected, code.value)
	}
	releaseURL := strings.TrimSpace(config.Data.Configs.BuiltinProviderConfigJSON)
	if releaseURL == "" {
		return "", fmt.Errorf("%w: the client configuration named no provider document", ErrMalformedResponse)
	}
	if !isHTTPSURL(releaseURL) {
		return "", fmt.Errorf("%w: the provider document is not served over HTTPS", ErrMalformedResponse)
	}
	return releaseURL, nil
}

// releaseCache holds the provider document by release URL, so a release whose
// address did not change is not downloaded again.
var releaseCache = struct {
	sync.Mutex
	documents map[string]zcodeProviderDocument
}{documents: map[string]zcodeProviderDocument{}}

// fetchReleaseDocument answers the provider document a release URL points at.
//
// The document is public: it is fetched without any credential, so a
// credential can never be handed to the address it names.
func fetchReleaseDocument(ctx context.Context, releaseURL string) (zcodeProviderDocument, error) {
	releaseCache.Lock()
	document, cached := releaseCache.documents[releaseURL]
	releaseCache.Unlock()
	if cached {
		return document, nil
	}
	status, payload, err := doZCode(ctx, configTimeout, zcodeRequest{
		method: http.MethodGet,
		url:    releaseURL,
		limit:  configBodyLimit,
	})
	if err != nil {
		return zcodeProviderDocument{}, err
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return zcodeProviderDocument{}, fmt.Errorf("%w: the provider document could not be downloaded", ErrVendorTransient)
		}
		return zcodeProviderDocument{}, fmt.Errorf("%w: the provider document could not be downloaded", ErrLoginRejected)
	}
	var parsed zcodeProviderDocument
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return zcodeProviderDocument{}, fmt.Errorf("%w: the provider document is not the answer this build reads", ErrMalformedResponse)
	}
	releaseCache.Lock()
	releaseCache.documents[releaseURL] = parsed
	releaseCache.Unlock()
	return parsed, nil
}

// fetchModels answers the effective model list from the vendor's own
// listing.
//
// It never mints a project access token: the client configuration is read
// with the ZCode token the sign-in already holds.
func fetchModels(ctx context.Context, env subscription.Env) (zcodeResolution, error) {
	return fetchModelsFor(ctx, env, bigModelStore, bigModelAccountProvider)
}

// fetchModelsFor answers one account provider's effective model list, read
// with the sign-in the named store keeps.
//
// The document is the same one for every plan on the account; only the
// provider rule it is resolved for differs.
func fetchModelsFor(ctx context.Context, env subscription.Env, store credentialStore, providerID string) (zcodeResolution, error) {
	creds, ok, err := store.load(ctx, env.DB, env.Home)
	if err != nil {
		return zcodeResolution{}, err
	}
	if !ok {
		return zcodeResolution{}, ErrNoLogin
	}
	if creds.JWT == "" {
		return zcodeResolution{}, ErrNoLogin
	}
	releaseURL, err := fetchReleaseURL(ctx, creds.JWT)
	if err != nil {
		return zcodeResolution{}, err
	}
	document, err := fetchReleaseDocument(ctx, releaseURL)
	if err != nil {
		return zcodeResolution{}, err
	}
	return resolveModelsFor(document, providerID)
}

// modelWindowCorrections raises the context windows the vendor provider
// document understates. owner 2026-12-20: the document's `.*glm-5\.4.*` rule
// caps GLM-5.4 at 500K while the model's context window is 1M (the shipped
// catalog states 1M for zhipuai/glm-5.4). The correction never lowers a window
// the document reports higher, and it is applied to the live resolution and
// the shipped fallback alike so every surface offers the same effective row.
var modelWindowCorrections = map[string]int64{
	"GLM-5.4": 1000000,
}

// applyModelWindowCorrections lays the local window corrections over a model
// list in place.
func applyModelWindowCorrections(models []zcodeModel) []zcodeModel {
	for i := range models {
		for id, window := range modelWindowCorrections {
			if strings.EqualFold(strings.TrimSpace(models[i].ID), id) && window > models[i].ContextWindow {
				models[i].ContextWindow = window
			}
		}
	}
	return models
}

// EffectiveModels answers the effective model list.
//
// A machine without a sign-in has no client configuration to ask, so it gets
// the shipped table. A live refresh that fails falls back to the same table,
// whose rows say they came from it: the console stays the authority. The local
// window corrections apply to both paths.
func EffectiveModels(ctx context.Context, env subscription.Env) []zcodeModel {
	resolution, err := fetchModels(ctx, env)
	if err != nil {
		return applyModelWindowCorrections(staticZcodeModels())
	}
	return applyModelWindowCorrections(resolution.Models)
}

// EffectiveStartPlanModels answers the Start Plan's effective model list.
//
// It is the same document read for the family's own provider rule, with
// the same fallback: a machine that cannot reach the vendor still sees the
// models the plan holds, marked as coming from the shipped table. The local
// window corrections apply to both paths.
func EffectiveStartPlanModels(ctx context.Context, env subscription.Env, family *startPlanFamily) []zcodeModel {
	resolution, err := fetchModelsFor(ctx, env, family.account.store, family.ruleID)
	if err != nil {
		return applyModelWindowCorrections(staticStartPlanModels())
	}
	return applyModelWindowCorrections(resolution.Models)
}

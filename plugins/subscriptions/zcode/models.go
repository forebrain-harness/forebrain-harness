// models.go resolves what models the account may use and what each of them
// is.
//
// ZCode does not ask an Anthropic-shaped /models endpoint: it asks the client
// configuration where the provider's rule document lives, downloads that
// document, and applies its rules in a fixed order. The order is the whole
// point — a rule that comes later overlays the one before it, so the same
// document answers differently depending on where a rule sits.
package zcode

import (
	"context"
	"encoding/json"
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

// zcodeModel is one model's effective metadata.
//
// The optional booleans are pointers: a model the vendor said nothing about
// is not a model the vendor said "no" to, and a surface has to be able to
// tell those two apart.
type zcodeModel struct {
	// ID is the wire id the vendor answers for.
	ID string
	// Name is the display name, when the listing carries one.
	Name string
	// ContextWindow is how many tokens the model takes.
	ContextWindow int64
	// MaxOutputTokens is how many tokens it answers with.
	MaxOutputTokens int64
	// Efforts are the thinking levels it offers, in wire order and without
	// "none": turning thinking off is not a level.
	Efforts []string
	// DefaultEffort is the level it marks as its default.
	DefaultEffort string
	// Modalities are the kinds of input it takes, each with an explicit
	// answer.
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

// zcodeModelFields is what a model entry or a rule states about a model.
//
// Every field is optional: a rule overlays only what it states, and a rule
// that states nothing changes nothing.
type zcodeModelFields struct {
	ContextWindow   *int64 `json:"contextWindow,omitempty"`
	MaxOutputTokens *int64 `json:"maxOutputTokens,omitempty"`
	// Efforts replaces the model's levels outright: an array is replaced,
	// not merged.
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort *string  `json:"defaultEffort,omitempty"`
	// InputModalities is the nested object that is merged: a kind the rule
	// states is answered, a kind it says nothing about keeps its answer.
	InputModalities               map[string]*bool `json:"inputModalities,omitempty"`
	SupportsToolCall              *bool            `json:"supportsToolCall,omitempty"`
	SupportsNativeWebSearch       *bool            `json:"supportsNativeWebSearch,omitempty"`
	SupportsMidConversationSystem *bool            `json:"supportsMidConversationSystem,omitempty"`
	SupportsJSONSchemaOutput      *bool            `json:"supportsJSONSchemaOutput,omitempty"`
}

// apply overlays the fields onto a model.
//
// A scalar is replaced, an array is replaced, and the nested modality object
// is merged one kind at a time.
func (f zcodeModelFields) apply(model *zcodeModel) {
	if f.ContextWindow != nil {
		model.ContextWindow = *f.ContextWindow
	}
	if f.MaxOutputTokens != nil {
		model.MaxOutputTokens = *f.MaxOutputTokens
	}
	if f.Efforts != nil {
		model.Efforts = append([]string(nil), f.Efforts...)
	}
	if f.DefaultEffort != nil {
		model.DefaultEffort = *f.DefaultEffort
	}
	for kind, answer := range f.InputModalities {
		if answer == nil {
			continue
		}
		if model.Modalities == nil {
			model.Modalities = llm.Modalities{}
		}
		model.Modalities[llm.Modality(strings.ToLower(strings.TrimSpace(kind)))] = *answer
	}
	if f.SupportsToolCall != nil {
		model.SupportsToolCall = f.SupportsToolCall
	}
	if f.SupportsNativeWebSearch != nil {
		model.SupportsNativeWebSearch = f.SupportsNativeWebSearch
	}
	if f.SupportsMidConversationSystem != nil {
		model.SupportsMidConversationSystem = f.SupportsMidConversationSystem
	}
	if f.SupportsJSONSchemaOutput != nil {
		model.SupportsJSONSchemaOutput = f.SupportsJSONSchemaOutput
	}
}

// zcodeModelEntry is one model in the provider document.
type zcodeModelEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Enabled absent means enabled; an explicit false removes the model.
	Enabled *bool `json:"enabled,omitempty"`
	zcodeModelFields
}

// zcodeRule is one overlay rule.
//
// The matchers are named after what they match: a model id, an api type, a
// site address, a provider, a template.
type zcodeRule struct {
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
	// Fields is what the rule states.
	Fields zcodeModelFields `json:"fields"`
}

// zcodeProviderDocument is the provider document the client configuration
// points at.
type zcodeProviderDocument struct {
	// Provider is the account provider the document describes.
	Provider string `json:"provider"`
	// APIType is the api type the provider's models answer for.
	APIType string `json:"apiType"`
	// BaseURL is the address the provider's models answer on.
	BaseURL string `json:"baseUrl"`
	// TemplateID is the template the provider's models come from, when it
	// has one. The account provider has none.
	TemplateID string `json:"templateId,omitempty"`
	// Models are the models the document lists.
	Models []zcodeModelEntry `json:"models"`
	// The rule families, in the order they are applied.
	ModelRules                []zcodeRule `json:"modelRules"`
	ModelAPIRules             []zcodeRule `json:"modelApiRules"`
	ProviderSiteRules         []zcodeRule `json:"providerSiteRules"`
	TemplateModelRules        []zcodeRule `json:"templateModelRules"`
	BuiltinProviderModelRules []zcodeRule `json:"builtinProviderModelRules"`
}

// resolveModels applies the document's rules to its model entries.
//
// The families are applied in a fixed order, and each rule overlays only what
// it states:
//
//  1. the model's own rules,
//  2. the model's api-type rules,
//  3. the provider site's rules,
//  4. the template's rules, and only when a template exists,
//  5. the built-in provider's rules for an exact model.
//
// A rule whose expression the Go regexp engine does not accept rejects the
// whole document: reading it as "matches everything" would change what the
// model is, and a document this build cannot read is one this build does not
// answer from.
func resolveModels(document zcodeProviderDocument) ([]zcodeModel, error) {
	endpoint := zcodeEndpoint{
		providerID: document.Provider,
		apiType:    document.APIType,
		baseURL:    document.BaseURL,
	}
	models := make([]zcodeModel, 0, len(document.Models))
	for _, entry := range document.Models {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		if entry.Enabled != nil && !*entry.Enabled {
			// A model the document disables is not a model.
			continue
		}
		model := zcodeModel{ID: id, Name: strings.TrimSpace(entry.Name)}
		entry.zcodeModelFields.apply(&model)
		for _, rule := range document.ModelRules {
			matched, err := rule.matchesModel(id, endpoint)
			if err != nil {
				return nil, err
			}
			if matched {
				rule.Fields.apply(&model)
			}
		}
		for _, rule := range document.ModelAPIRules {
			matched, err := rule.matchesModelAPI(id, endpoint)
			if err != nil {
				return nil, err
			}
			if matched {
				rule.Fields.apply(&model)
			}
		}
		for _, rule := range document.ProviderSiteRules {
			matched, err := rule.matchesSite(id, endpoint)
			if err != nil {
				return nil, err
			}
			if matched {
				rule.Fields.apply(&model)
			}
		}
		// The template's rules only apply to a template that exists: the
		// account provider has none, and a rule must not invent one.
		if document.TemplateID != "" {
			for _, rule := range document.TemplateModelRules {
				matched, err := rule.matchesModel(id, endpoint)
				if err != nil {
					return nil, err
				}
				if matched {
					rule.Fields.apply(&model)
				}
			}
		}
		for _, rule := range document.BuiltinProviderModelRules {
			matched, err := rule.matchesBuiltin(endpoint, id)
			if err != nil {
				return nil, err
			}
			if matched {
				rule.Fields.apply(&model)
			}
		}
		models = append(models, model)
	}
	return models, nil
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
func (r zcodeRule) matchesModel(id string, endpoint zcodeEndpoint) (bool, error) {
	if r.ModelMatch == "" {
		return true, nil
	}
	return fullMatch(r.ModelMatch, id)
}

// matchesModelAPI answers whether an api-type rule applies to the model.
//
// Both matchers must hold: the rule names a model and an api type.
func (r zcodeRule) matchesModelAPI(id string, endpoint zcodeEndpoint) (bool, error) {
	if r.APITypeMatch != "" && !strings.EqualFold(r.APITypeMatch, endpoint.apiType) {
		return false, nil
	}
	return r.matchesModel(id, endpoint)
}

// matchesSite answers whether a provider-site rule applies to the model.
//
// The site is matched against the normalized address, so a rule's expression
// and the endpoint's address compare the same way.
func (r zcodeRule) matchesSite(id string, endpoint zcodeEndpoint) (bool, error) {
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

// matchesBuiltin answers whether a built-in provider rule applies.
//
// The provider and the model are named exactly: this family is the last
// word about one provider's one model.
func (r zcodeRule) matchesBuiltin(endpoint zcodeEndpoint, id string) (bool, error) {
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
		return false, fmt.Errorf("%w: the rule expression is not one this build reads", ErrMalformedResponse)
	}
	return compiled.MatchString(value), nil
}

// normalizeBaseURL lowercases the scheme and the host and drops a trailing
// slash, so a rule's expression and the endpoint's address compare the same
// way.
func normalizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimSuffix(strings.ToLower(trimmed), "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimSuffix(parsed.Path, "/")
	return strings.TrimSuffix(parsed.String(), "/")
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
func fetchModels(ctx context.Context, env subscription.Env) ([]zcodeModel, error) {
	creds, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoLogin
	}
	if creds.JWT == "" {
		return nil, ErrNoLogin
	}
	releaseURL, err := fetchReleaseURL(ctx, creds.JWT)
	if err != nil {
		return nil, err
	}
	document, err := fetchReleaseDocument(ctx, releaseURL)
	if err != nil {
		return nil, err
	}
	return resolveModels(document)
}

// EffectiveModels answers the effective model list.
//
// A machine without a sign-in has no client configuration to ask, so it gets
// the shipped table. A live refresh that fails falls back to the same table,
// whose rows say they came from it: the console stays the authority.
func EffectiveModels(ctx context.Context, env subscription.Env) []zcodeModel {
	models, err := fetchModels(ctx, env)
	if err != nil {
		return staticZcodeModels()
	}
	return models
}

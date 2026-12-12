// plugin.go is the plugin's front door: it registers the zcode provider
// (pkg/config), its LLM factory (pkg/llm) and its sign-in (pkg/subscription)
// the moment the binary blank-imports this package — which
// scripts/gen-subscription-plugins.sh arranges. Nothing here runs when the
// plugin directory is absent from a build.
//
// The sign-in is ZCode's own CLI flow: the user approves it in a browser and
// the project access token it mints is the credential every request carries.
package zcode

import (
	"context"
	"errors"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/anthropic"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/google/uuid"
)

// The plan this subscription offers.
const (
	// planCodingPlan is the plan the BigModel personal GLM Coding Plan
	// is filed under.
	planCodingPlan = "coding-plan"
	// planCodingPlanLabel is the plan's display name.
	planCodingPlanLabel = "GLM Coding Plan"
	// planDetail is the line an account page shows under the account's
	// name.
	planDetail = "BigModel Coding Plan"
	// catalogProvider is the provider whose catalog entry describes these
	// models' official data.
	catalogProvider = "zhipuai"
	// defaultModelID is the model the plan offers first.
	defaultModelID = "GLM-5.4"
	// clientKeyPlaceholder is the key the Anthropic client is built with.
	//
	// The client insists on a key, and this one carries none: the
	// credential travels in the transport, which replaces the placeholder
	// with the project access token before the request goes out.
	clientKeyPlaceholder = "zcode-client"
)

func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: providerID, Label: "ZCode GLM Coding Plan", LabelZH: "智谱 GLM Coding Plan",
		Hint:        "Sign in with ZCode",
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     zcodeInferenceEndpoint,
			APIPath:     config.APIPathAnthropicMessages,
			ChoiceLabel: "Sign in with ZCode",
			Hint:        "Use the GLM Coding Plan your ZCode account holds",
		}},
	})
	llm.RegisterProviderFactory(providerID, newZCodeLLM)
	subscription.Register(zcodeSubscription{})
}

// newZCodeLLM is the factory the run configuration calls for a zcode model
// row.
//
// The client is the Anthropic one, unchanged: the signing, the body mapping
// and the credential all live in the transport underneath it, so the message
// conversion, the replayed thinking, the prompt caching, the tool calls and
// the stream parsing stay the ones this repository already has.
func newZCodeLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" {
		baseURL = zcodeInferenceEndpoint
	}
	effort := effortOf(req.ParamsJSON)
	maxTokens := int64(req.MaxOutputTokens)
	if maxTokens <= 0 {
		maxTokens = int64(llm.OutputTokenCap(req.Provider, req.Model, 0))
	}
	transport := newTransport(root, nil, baseURL, maxTokens, effort, defaultModelEffort)
	inner := anthropic.NewAgentLLMWithTransport(clientKeyPlaceholder, baseURL, req.Model, maxTokens, transport, effort)
	return zcodeLLM{inner: inner}, nil
}

// effortOf is the thinking level the row selected.
//
// The row's own params carry it; a row that names none has no level, and the
// model offers its own default.
func effortOf(paramsJSON []byte) string {
	params, err := config.ParseLLMRequestParamsJSON(string(paramsJSON))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(config.ReasoningEffort(params))
}

// zcodeLLM is the Anthropic client with one addition.
//
// Every Execute carries one trace id, so every request and every
// continuation of that Execute share it: the vendor's trace is one
// conversation, not one HTTP call.
type zcodeLLM struct {
	inner llm.LLM
}

// Execute runs one conversation under one trace id.
func (l zcodeLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	return l.inner.Execute(withTraceID(ctx, uuid.NewString()), messages, tools)
}

// The sign-in surface entry.
//
// The credential is the project access token the sign-in mints, and the
// models are the ones the account's own provider document names. The type
// itself is the shell plan 491 shipped; the contract it now answers is the
// one every surface drives a sign-in through.
var _ subscription.Subscription = zcodeSubscription{}

// Label is the name the sign-in list shows.
func (zcodeSubscription) Label() (en, zh string) {
	return "ZCode GLM Coding Plan", "智谱 GLM Coding Plan"
}

// Flows lists the flow kinds this sign-in supports.
//
// The CLI flow shows a code the user confirms in the vendor's own page, so
// every surface drives it the one way it can.
func (zcodeSubscription) Flows() []string {
	return []string{subscription.FlowDeviceCode}
}

// Probe answers how the sign-in stands.
//
// The probe asks the vendor once, with a token that is good for another
// call: a sign-in the vendor still accepts is usable, one it refuses is
// dead, and one it did not answer is unreachable.
func (zcodeSubscription) Probe(ctx context.Context, env subscription.Env) turn.SignInCheck {
	_, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
	if !ok {
		return turn.SignInCheck{State: turn.SignInMissing}
	}
	_, err = EnsureFreshCredentials(ctx, env, CredentialOptions{})
	switch {
	case err == nil:
		return turn.SignInCheck{State: turn.SignInUsable}
	case errors.Is(err, ErrNoLogin):
		return turn.SignInCheck{State: turn.SignInMissing}
	case errors.Is(err, ErrLoginRejected):
		return turn.SignInCheck{State: turn.SignInDead, Err: err}
	default:
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
}

// Account names the account the sign-in belongs to.
//
// Only the stored display fields are shown: the account's own name and the
// plan it holds.
func (zcodeSubscription) Account(ctx context.Context, env subscription.Env) (subscription.Account, bool, error) {
	creds, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil || !ok {
		return subscription.Account{}, false, err
	}
	name := strings.TrimSpace(creds.User.Name)
	if name == "" {
		name = strings.TrimSpace(creds.User.UserID)
	}
	if name == "" {
		return subscription.Account{}, false, nil
	}
	return subscription.Account{Name: name, Detail: planDetail}, true, nil
}

// Logout removes Forebrain's own sign-in.
//
// The model rows stay: they are the user's own rows, and a sign-in that
// comes back fills them again.
func (zcodeSubscription) Logout(ctx context.Context, env subscription.Env) error {
	return clearCredentials(ctx, env.DB, env.Home)
}

// Start begins the CLI sign-in.
//
// The flow hands over the address the person has to open; the surface opens
// it, because only a surface in front of the person can.
func (zcodeSubscription) Start(ctx context.Context, env subscription.Env, flow string) (subscription.Login, error) {
	login, err := NewLogin(ctx, env)
	if err != nil {
		return nil, err
	}
	return &zcodeSubscriptionLogin{login: login, env: env}, nil
}

// zcodeSubscriptionLogin is the Login handle the surfaces drive.
type zcodeSubscriptionLogin struct {
	login *zcodeLogin
	env   subscription.Env
}

// AuthorizeURL is the address the person has to open.
func (l *zcodeSubscriptionLogin) AuthorizeURL() string { return l.login.AuthorizeURL() }

// UserCode is always empty: this flow confirms in the vendor's own page.
func (l *zcodeSubscriptionLogin) UserCode() string { return "" }

// Submit answers that this sign-in takes nothing to paste.
func (l *zcodeSubscriptionLogin) Submit(context.Context, string) error {
	return errors.New("this sign-in is confirmed in ZCode's own page; there is no address to paste")
}

// Wait blocks until the sign-in ends.
func (l *zcodeSubscriptionLogin) Wait(ctx context.Context) error { return l.login.Wait(ctx, l.env) }

// Cancel stops the sign-in.
func (l *zcodeSubscriptionLogin) Cancel() { l.login.Cancel() }

// Offers lists the models the account's plan offers.
//
// The listing is the vendor's own provider document, and the shipped table
// is the fallback: a machine that cannot reach the vendor still sees the
// models the plan holds, marked as coming from the table.
func (zcodeSubscription) Offers(ctx context.Context, env subscription.Env) ([]subscription.Offer, error) {
	models := EffectiveModels(ctx, env)
	if len(models) == 0 {
		return nil, errors.New("zcode: the account's models could not be read; sign in again")
	}
	offers := make([]subscription.Offer, 0, len(models))
	for _, model := range models {
		offers = append(offers, offerFor(model))
	}
	return offers, nil
}

// offerFor is one model's offer.
//
// The row is keyless: the login is the credential, and the endpoint is the
// protocol's own Anthropic-compatible one.
func offerFor(model zcodeModel) subscription.Offer {
	return subscription.Offer{
		Subscription:                  providerID,
		Plan:                          planCodingPlan,
		PlanLabel:                     planCodingPlanLabel,
		Provider:                      providerID,
		Model:                         model.ID,
		BaseURL:                       zcodeInferenceEndpoint,
		APIPath:                       zcodeInferencePath,
		CatalogProvider:               catalogProvider,
		ContextWindow:                 model.ContextWindow,
		Modalities:                    model.Modalities,
		Default:                       model.ID == defaultModelID,
		Efforts:                       model.Efforts,
		DefaultEffort:                 model.DefaultEffort,
		MaxOutputTokens:               model.MaxOutputTokens,
		SupportsToolCall:              model.SupportsToolCall,
		SupportsNativeWebSearch:       model.SupportsNativeWebSearch,
		SupportsMidConversationSystem: model.SupportsMidConversationSystem,
		SupportsJSONSchemaOutput:      model.SupportsJSONSchemaOutput,
		FromStaticList:                model.FromStaticList,
	}
}

// Provision writes the chosen offers as model rows.
//
// The rows carry no key: the login is the credential.
func (zcodeSubscription) Provision(ctx context.Context, env subscription.Env, offers []subscription.Offer, opts subscription.ProvisionOptions) ([]string, error) {
	return subscription.ProvisionRows(ctx, env, offers, providerID)
}

// RefreshKey answers that there is no key to fetch again.
//
// The sign-in is the credential: there is no key behind it.
func (zcodeSubscription) RefreshKey(ctx context.Context, env subscription.Env, modelID string) error {
	return subscription.ErrNoKeyToRefresh
}

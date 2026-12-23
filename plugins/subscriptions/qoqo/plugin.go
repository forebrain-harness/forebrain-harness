// plugin.go is the plugin's front door: it registers the qoqo provider
// (pkg/config), its LLM factory (pkg/llm), and its sign-in (pkg/subscription)
// the moment the binary blank-imports this package — which
// scripts/gen-subscription-plugins.sh arranges. Nothing here runs when the
// plugin directory is absent from a build.
//
// The sign-in is a local import: it checks that this machine's QoQo engine is
// running and its proxy answers with a pool card, and reads nothing from
// QoQo's vault. Every request then flows through QoQo's local MITM proxy, which
// re-signs it with the active pool card.
package qoqo

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func init() {
	// The last cached live listing (or the static table when no cache exists)
	// keeps capabilities and display names available before the first live
	// listing replaces it.
	root, _ := home.Root()
	installBuiltinModels(startupModelList(root))
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: "qoqo", Label: "QoQo", LabelZH: "QoQo 号池",
		Hint:        "Use the credits of your local QoQo card pool",
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     GatewayBaseURL,
			ChoiceLabel: "Sign in with QoQo",
			Hint:        "Import the local QoQo proxy; requests bill its active pool card",
		}},
	})
	llm.RegisterProviderFactory("qoqo", newQoQoLLM)
	subscription.Register(qoqoSubscription{})
}

// newQoQoLLM is the factory the run configuration calls for a qoqo model row:
// a Chat Completions client whose transport speaks the Qoder protocol through
// QoQo's local MITM proxy.
func newQoQoLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	transport := &Transport{Home: root}
	return openai.NewCompatLLMWithTransport(
		"",           // the credential is fabricated; QoQo signs the request
		InferBaseURL, // rewritten by the transport anyway
		req.Model,
		0,
		req.MaxOutputTokens,
		"",
		req.ParamsJSON,
		transport,
	), nil
}

// qoqoSubscription is the sign-in surface entry: a local import of the QoQo
// proxy, offering the models the active card pool serves.
type qoqoSubscription struct{}

func (qoqoSubscription) ID() string             { return "qoqo" }
func (qoqoSubscription) Label() (en, zh string) { return "QoQo", "QoQo 号池" }

// Flows lists the flow kinds this sign-in supports. It has no browser and
// no code to type, so every surface drives it the one way it can.
func (qoqoSubscription) Flows() []string {
	return []string{subscription.FlowDeviceCode}
}

// Probe answers how the sign-in stands without touching the network: the
// stored record is the whole answer, and a pool call here would slow the
// account page down and spend the pool's credits.
func (qoqoSubscription) Probe(ctx context.Context, env subscription.Env) turn.SignInCheck {
	_, ok, err := loadSignIn(ctx, env.DB, env.Home)
	if err != nil {
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
	if !ok {
		return turn.SignInCheck{State: turn.SignInMissing}
	}
	return turn.SignInCheck{State: turn.SignInUsable}
}

// Account names the pool this machine signed in to. The name is the whole
// visible account line; the rotating card email is never read or shown.
func (qoqoSubscription) Account(ctx context.Context, env subscription.Env) (subscription.Account, bool, error) {
	_, ok, err := loadSignIn(ctx, env.DB, env.Home)
	if err != nil || !ok {
		return subscription.Account{}, false, err
	}
	return subscription.Account{Name: "QoQo 号池"}, true, nil
}

// Logout removes the stored sign-in and answers whether an external source
// will sign this machine in again: the local QoQo install, which the next
// sign-in imports back.
func (qoqoSubscription) Logout(ctx context.Context, env subscription.Env) error {
	if err := clearSignIn(ctx, env.DB, env.Home); err != nil {
		return err
	}
	if _, err := loadConfig(); err == nil {
		return fmt.Errorf("%w: the local QoQo install is still here and will be imported again next sign-in", subscription.ErrExternalLogin)
	}
	return nil
}

// Start imports the local QoQo proxy. There is no address to open and no code
// to type: the running engine is the whole confirmation.
func (qoqoSubscription) Start(ctx context.Context, env subscription.Env, flow string) (subscription.Login, error) {
	l := &qoqoLogin{done: make(chan struct{})}
	flowCtx, cancel := context.WithCancel(ctx)
	l.cancel = cancel
	go func() {
		defer close(l.done)
		signIn, err := importLocal(flowCtx)
		if err == nil {
			err = saveSignIn(flowCtx, env.DB, env.Home, signIn)
		}
		l.mu.Lock()
		l.err = err
		l.mu.Unlock()
	}()
	return l, nil
}

// qoqoLogin is the Login handle of the local import.
type qoqoLogin struct {
	mu     sync.Mutex
	err    error
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// AuthorizeURL is always empty: this sign-in opens nothing.
func (l *qoqoLogin) AuthorizeURL() string { return "" }

// UserCode is always empty: this sign-in shows no code.
func (l *qoqoLogin) UserCode() string { return "" }

// Submit answers that this sign-in takes nothing to paste.
func (l *qoqoLogin) Submit(context.Context, string) error {
	return errors.New("this sign-in reads the local QoQo proxy; there is no code to paste")
}

// Wait blocks until the import ends: signed in, failed, or the caller's own
// context ended.
func (l *qoqoLogin) Wait(ctx context.Context) error {
	select {
	case <-l.done:
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.err
	case <-ctx.Done():
		l.Cancel()
		return ctx.Err()
	}
}

// Cancel stops the import.
func (l *qoqoLogin) Cancel() { l.once.Do(func() { l.cancel() }) }

// Offers lists the models the pool serves: the live listing through QoQo's
// proxy when it answers, the static fallback otherwise — always carrying the
// endpoint the transport owns.
func (qoqoSubscription) Offers(ctx context.Context, env subscription.Env) ([]subscription.Offer, error) {
	records, err := FetchModels(ctx, env.DB, env.Home)
	if err != nil {
		return nil, err
	}
	installBuiltinModels(records)
	offers := make([]subscription.Offer, 0, len(records))
	for _, record := range records {
		levels, defaultEffort, off := record.thinkingLevels()
		offers = append(offers, subscription.Offer{
			Subscription:  "qoqo",
			Provider:      "qoqo",
			Model:         record.Key,
			Name:          record.DisplayName,
			BaseURL:       InferBaseURL,
			APIPath:       "/algo" + inferPath,
			ContextWindow: record.contextWindow(),
			Modalities:    qoqoModalities(record),
			Default:       defaultCheckedModels[record.Key] || record.IsDefault,
			Efforts:       levels,
			DefaultEffort: defaultEffort,
			// The listing is the closed answer to "can thinking be turned off":
			// a model without the switch states no.
			ReasoningOff: &off,
		})
	}
	return offers, nil
}

// qoqoModalities is the listing's answer about the kinds of input the model
// takes. The listing names images and nothing else, so only that kind is
// characterized — the others stay undeclared, and the catalog answers for them.
func qoqoModalities(record qoderModelRecord) llm.Modalities {
	return llm.Modalities{llm.ModalityImage: record.IsVL}
}

// Provision writes the chosen models as login-backed rows.
func (qoqoSubscription) Provision(ctx context.Context, env subscription.Env, offers []subscription.Offer, _ subscription.ProvisionOptions) ([]string, error) {
	return subscription.ProvisionRows(ctx, env, offers, "qoqo")
}

// RefreshKey: the sign-in is the credential; there is no key to fetch again.
func (qoqoSubscription) RefreshKey(context.Context, subscription.Env, string) error {
	return subscription.ErrNoKeyToRefresh
}

// Usage reports the pool's remaining credits through QoQo's proxy.
func (qoqoSubscription) Usage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	return qoqoUsage(ctx, env)
}

// The capabilities this subscription declares, pinned at compile time so a
// method signature cannot drift from the interfaces the surfaces assert.
var (
	_ subscription.UsageReader   = qoqoSubscription{}
	_ subscription.AccountReader = qoqoSubscription{}
	_ subscription.LogoutRemover = qoqoSubscription{}
)

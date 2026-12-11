// plugin.go is the plugin's front door: it registers the qkey provider
// (pkg/config), its LLM factory (pkg/llm), and its sign-in (pkg/subscription)
// the moment the binary blank-imports this package — which
// scripts/gen-subscription-plugins.sh arranges. Nothing here runs when the
// plugin directory is absent from a build.
//
// The sign-in is a local import: it reads the credential QKey itself sealed
// and asks the card server for nothing, so signing in here can never
// invalidate the owner's QKey.
package qkey

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: "qkey", Label: "QKey", LabelZH: "QKey 中转",
		Hint:        "Use the credits of your QKey relay",
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     relayBaseURL,
			ChoiceLabel: "Sign in with QKey",
			Hint:        "Import the credential from your local QKey install",
		}},
	})
	llm.RegisterProviderFactory("qkey", newQKeyLLM)
	subscription.Register(qkeySubscription{})
}

// newQKeyLLM is the factory the run configuration calls for a qkey model
// row: a Chat Completions client whose transport signs every request the
// way QKey's own client does.
func newQKeyLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	transport := &Transport{Home: root}
	return openai.NewCompatLLMWithTransport(
		"",           // the credential is the HMAC key, never an API key
		relayBaseURL, // the relay's own endpoint
		req.Model,
		0,
		req.MaxOutputTokens,
		"",
		req.ParamsJSON,
		transport,
	), nil
}

// qkeySubscription is the sign-in surface entry: a local import of the
// credential QKey sealed, offering the models the relay serves.
type qkeySubscription struct{}

func (qkeySubscription) ID() string             { return "qkey" }
func (qkeySubscription) Label() (en, zh string) { return "QKey", "QKey 中转" }

// Flows lists the flow kinds this sign-in supports. It has no browser and
// no code to type, so every surface drives it the one way it can.
func (qkeySubscription) Flows() []string {
	return []string{subscription.FlowDeviceCode}
}

// Probe answers how the sign-in stands without touching the network: the
// stored credential is the whole answer, and a relay call here would slow
// the account page down and cost the user credits.
func (qkeySubscription) Probe(ctx context.Context, env subscription.Env) turn.SignInCheck {
	_, ok, err := loadCredential(ctx, env.DB, env.Home)
	if err != nil {
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
	if !ok {
		return turn.SignInCheck{State: turn.SignInMissing}
	}
	return turn.SignInCheck{State: turn.SignInUsable}
}

// Account names the card the credential belongs to, masked: the first
// twelve characters, an ellipsis and the last six. The full card number
// never leaves the process.
func (qkeySubscription) Account(ctx context.Context, env subscription.Env) (subscription.Account, bool, error) {
	credential, ok, err := loadCredential(ctx, env.DB, env.Home)
	if err != nil || !ok {
		return subscription.Account{}, false, err
	}
	name := ""
	for _, code := range credential.Codes {
		if masked := maskedCode(code); masked != "" {
			name = masked
			break
		}
	}
	if name == "" {
		name = credential.Device
	}
	if name == "" {
		return subscription.Account{}, false, nil
	}
	return subscription.Account{Name: name, Detail: "QKey relay"}, true, nil
}

// Logout removes the stored credential and answers whether an external
// source will sign this machine in again: the local QKey install, which the
// next sign-in imports back (read-only, as always).
func (qkeySubscription) Logout(ctx context.Context, env subscription.Env) error {
	if err := clearCredential(ctx, env.DB, env.Home); err != nil {
		return err
	}
	if dir, err := stateDir(); err == nil {
		if _, err := os.Stat(dir); err == nil {
			return fmt.Errorf("%w: the local QKey install is still here and will be imported again the next time you sign in", subscription.ErrExternalLogin)
		}
	}
	return nil
}

// Start imports the credential QKey sealed. There is no address to open and
// no code to type: the local install is the whole confirmation.
func (qkeySubscription) Start(ctx context.Context, env subscription.Env, flow string) (subscription.Login, error) {
	l := &qkeyLogin{done: make(chan struct{})}
	flowCtx, cancel := context.WithCancel(ctx)
	l.cancel = cancel
	go func() {
		defer close(l.done)
		credential, err := importLocal(flowCtx)
		if err == nil {
			err = saveCredential(flowCtx, env.DB, env.Home, credential)
		}
		l.mu.Lock()
		l.err = err
		l.mu.Unlock()
	}()
	return l, nil
}

// qkeyLogin is the Login handle of the local import.
type qkeyLogin struct {
	mu     sync.Mutex
	err    error
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// AuthorizeURL is always empty: this sign-in opens nothing.
func (l *qkeyLogin) AuthorizeURL() string { return "" }

// UserCode is always empty: this sign-in shows no code.
func (l *qkeyLogin) UserCode() string { return "" }

// Submit answers that this sign-in takes nothing to paste.
func (l *qkeyLogin) Submit(context.Context, string) error {
	return errors.New("this sign-in reads the credential from your local QKey install; there is no code to paste")
}

// Wait blocks until the import ends: signed in, failed, or the caller's own
// context ended.
func (l *qkeyLogin) Wait(ctx context.Context) error {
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
func (l *qkeyLogin) Cancel() { l.once.Do(func() { l.cancel() }) }

// Offers lists the models the relay serves: one row per id the relay's own
// catalogue names.
func (qkeySubscription) Offers(ctx context.Context, env subscription.Env) ([]subscription.Offer, error) {
	credential, ok, err := loadCredential(ctx, env.DB, env.Home)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("qkey: no QKey credential is stored; run /connect to sign in")
	}
	ids, err := fetchCatalog(ctx, credential, func(ctx context.Context) (Credential, error) {
		return refreshCredential(ctx, env)
	})
	if err != nil {
		return nil, err
	}
	return offersFromCatalog(ids), nil
}

// Provision writes the chosen models as login-backed rows.
func (qkeySubscription) Provision(ctx context.Context, env subscription.Env, offers []subscription.Offer, _ subscription.ProvisionOptions) ([]string, error) {
	return subscription.ProvisionRows(ctx, env, offers, "qkey")
}

// RefreshKey: the credential is the login; there is no key to fetch again.
func (qkeySubscription) RefreshKey(context.Context, subscription.Env, string) error {
	return subscription.ErrNoKeyToRefresh
}

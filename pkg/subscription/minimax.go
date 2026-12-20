// The MiniMax M plan: one device-code sign-in per first-party grant and
// account system, spending the subscription's quota through that grant's own
// inference root.
//
// Two grants reach the same plan (package pkg/llm/minimax documents them):
// MiniMax Code, the agent app, which bills through the agent backend, and the
// MiniMax CLI grant, which is the route the vendor documents for third-party
// tools. Each exists in both account systems, so one sign-in is one (grant,
// region) pair — four rows, each with its own provider id, its own credentials
// and its own model rows. A login belongs to one of them; logging in to a
// second one leaves the first alone.
//
// What a sign-in unlocks is answered live (the official model catalog snapshot
// for the MiniMax Code grant, the Anthropic-compatible listing for the CLI
// grant) and falls back to the models the official agent client ships, marked
// as a static list, so a listing that fails still shows the plan the account
// paid for. A login the
// vendor refuses — a refused credential, or a request it bounces to another host
// — is reported instead: that plan could not be called. The context window
// rides the live snapshot's model entry (a range is read at its maximum);
// input kinds and thinking levels come from the shipped catalog (their rows
// name it as their data provider), never from a second table here.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// minimaxCatalogProvider is the provider whose official model data describes a
// MiniMax row: the API-key provider's catalog rows carry the windows, output
// limits and thinking levels for every MiniMax model, so a plan row names it
// instead of restating them.
const minimaxCatalogProvider = "minimax"

// minimaxDefaultModel is the model a fresh listing preselects, the same
// first-run default the official agent client ships.
const minimaxDefaultModel = "MiniMax-M3.1-Flash"

// minimaxSignIn is one MiniMax M plan sign-in: a grant in an account system.
type minimaxSignIn struct {
	provider string
	en, zh   string
}

// minimaxSignIns is every MiniMax sign-in this build offers, in display order:
// the agent grant first in both account systems, then the CLI grant.
var minimaxSignIns = []minimaxSignIn{
	{
		provider: minimax.ProviderID(minimax.IdentityCode, minimax.RegionGlobal),
		en:       "MiniMax Code (Global)",
		zh:       "MiniMax Code（国际站）",
	},
	{
		provider: minimax.ProviderID(minimax.IdentityCode, minimax.RegionCN),
		en:       "MiniMax Code (China)",
		zh:       "MiniMax Code（国内）",
	},
	{
		provider: minimax.ProviderID(minimax.IdentityPlan, minimax.RegionGlobal),
		en:       "MiniMax M Plan (Global)",
		zh:       "MiniMax M 计划（国际站）",
	},
	{
		provider: minimax.ProviderID(minimax.IdentityPlan, minimax.RegionCN),
		en:       "MiniMax M Plan (China)",
		zh:       "MiniMax M 计划（国内）",
	},
}

// minimaxSubscriptions is the entries Registry() shows.
func minimaxSubscriptions() []Subscription {
	subs := make([]Subscription, 0, len(minimaxSignIns))
	for _, signIn := range minimaxSignIns {
		subs = append(subs, signIn)
	}
	return subs
}

// minimaxAPI is the part of one sign-in this subscription drives: the stored
// login, the live model listing, and the plan meter. *minimax.Client implements
// it; the seam exists so a test drives every step without a browser and without
// talking to MiniMax.
type minimaxAPI interface {
	Load(ctx context.Context) (minimax.Credentials, error)
	FetchModels(ctx context.Context) ([]minimax.ModelInfo, error)
	FetchUsage(ctx context.Context) (minimax.Usage, error)
}

// The three calls this subscription makes, as variables for the same reason
// pkg/subscription's other subscriptions keep theirs: a surface's behaviour is
// tested without a vendor.
var (
	minimaxLogin  = minimax.LoginDeviceFlow
	minimaxNewAPI = func(provider, home string) (minimaxAPI, error) {
		return minimax.NewClient(provider, home)
	}
	minimaxRevoke = minimax.Revoke
	// minimaxAccountName names a stored login, reading the account API when
	// the login's token carries no name of its own.
	minimaxAccountName = minimax.AccountName
)

func (m minimaxSignIn) ID() string { return m.provider }

func (m minimaxSignIn) Label() (en, zh string) { return m.en, m.zh }

// Flows is the device code alone: the user confirms a short code and the flow
// polls for the token, so nothing has to reach this machine and any surface can
// drive the same sign-in.
func (m minimaxSignIn) Flows() []string { return []string{FlowDeviceCode} }

// Probe answers whether this machine already holds the login, read locally: the
// stored credential parses, so the sign-in page can skip the browser flow and go
// straight to the models. It deliberately makes no request — the provider page
// shows every subscription at once, and four network round trips there would
// make the page slow for a question the credential already answers. A login
// whose refresh token died reads as usable until a request says otherwise, and
// that answer ("login expired; run /connect again") is what the user acts on.
func (m minimaxSignIn) Probe(ctx context.Context, env Env) turn.SignInCheck {
	api, err := minimaxNewAPI(m.provider, env.Home)
	if err != nil {
		return turn.SignInCheck{State: turn.SignInMissing, Err: err}
	}
	if _, err := api.Load(ctx); err != nil {
		return turn.SignInCheck{State: turn.SignInMissing}
	}
	return turn.SignInCheck{State: turn.SignInUsable}
}

// Start begins the device-code sign-in. The browser is opened here: this flow
// runs on the machine the user is sitting in front of, and a surface that cannot
// open one shows the URL the handle carries.
func (m minimaxSignIn) Start(ctx context.Context, env Env, flow string) (Login, error) {
	if flow != FlowDeviceCode {
		return nil, fmt.Errorf("MiniMax has no %q sign-in", flow)
	}
	return startLogin(ctx, nil, func(flowCtx context.Context, l *login) error {
		// out is discarded: the surface is the progress display. The opener is
		// an explicit no-op rather than nil — nil means "open the system
		// browser", and only the surface knows whether this machine is the one
		// with the user's browser. A surface that can opens AuthorizeURL itself.
		_, err := minimaxLogin(flowCtx, env.Home, m.provider, io.Discard,
			func(string) error { return nil },
			func(info minimax.LoginInfo) {
				// Published as one snapshot: the account server names the
				// address and the code in one answer, so a page reading them
				// cannot catch half of it. The code's own deadline rides along
				// so a countdown counts to the moment the flow stops asking.
				l.setDeviceCode(strings.TrimSpace(info.VerificationURL), strings.TrimSpace(info.UserCode), info.ExpiresAt)
			},
			// The surfaces have their own progress display.
			nil,
		)
		return err
	}), nil
}

// Offers lists what the plan lets this account call: the live listing when it
// answers, the client's own models otherwise, marked as a static list so a
// page can say the console is the authority. Every offer carries the endpoint
// the grant implies — never one the caller supplied.
func (m minimaxSignIn) Offers(ctx context.Context, env Env) ([]Offer, error) {
	api, err := minimaxNewAPI(m.provider, env.Home)
	if err != nil {
		return nil, err
	}
	if _, err := api.Load(ctx); err != nil {
		return nil, fmt.Errorf("this machine holds no MiniMax sign-in; sign in first: %w", err)
	}
	identity, region, ok := minimax.ParseProvider(m.provider)
	if !ok {
		return nil, fmt.Errorf("unknown MiniMax provider %q", m.provider)
	}
	base := minimax.InferenceBase(identity, region)
	models, listErr := api.FetchModels(ctx)
	if listErr != nil && minimaxLoginRefused(listErr) {
		// The login is stored but the vendor will not serve it — a credential
		// it refuses, or a request it bounces to another host. Answering with
		// the static list would promise a plan whose first message fails, so
		// the page says what happened instead.
		return nil, fmt.Errorf("MiniMax refused this login: %w", listErr)
	}
	static := listErr != nil
	if static {
		models = make([]minimax.ModelInfo, 0, len(minimax.FallbackModelIDs))
		for _, id := range minimax.FallbackModelIDs {
			models = append(models, minimax.ModelInfo{ID: id})
		}
	}
	offers := make([]Offer, 0, len(models))
	for i, model := range models {
		offers = append(offers, Offer{
			Subscription:  m.provider,
			Provider:      m.provider,
			Model:         model.ID,
			Name:          model.Name,
			BaseURL:       base,
			APIPath:       appcfg.APIPathAnthropicMessages,
			ContextWindow: model.ContextWindow,
			// The snapshot states the window's maximum on the offer; a
			// static fallback states none (0) and the catalog answers. The
			// listing characterizes no input modality, so every kind stays
			// undeclared: the row answers for none of them, and the catalog
			// entry the row names answers for the model.
			//
			// The rows this sign-in writes are filed under the API-key
			// provider's catalog entries, so a surface that asks the catalog
			// about the model before the row exists asks that entry.
			CatalogProvider: minimaxCatalogProvider,
			Default:         model.ID == minimaxDefaultModel || (i == 0 && !hasModel(models, minimaxDefaultModel)),
			FromStaticList:  static,
		})
	}
	return offers, nil
}

func hasModel(models []minimax.ModelInfo, id string) bool {
	for _, model := range models {
		if model.ID == id {
			return true
		}
	}
	return false
}

// minimaxLoginRefused reports an error that is about the credential rather than
// about the network: the vendor answered, and would not serve this login. Those
// are the failures a page must say out loud instead of papering over with the
// static model list — a listing that timed out is worth a fallback, a login the
// vendor refuses is not.
func minimaxLoginRefused(err error) bool {
	var redirect *minimax.RedirectError
	if errors.As(err, &redirect) {
		return true
	}
	var refused *minimax.ModelsError
	if errors.As(err, &refused) {
		return refused.StatusCode == http.StatusUnauthorized || refused.StatusCode == http.StatusForbidden
	}
	return false
}

// Provision writes the chosen models as rows. There is no key to store: the
// login is the credential, and the row names it. Each row also names the catalog
// provider its official data lives under, so the output limit, input kinds and
// thinking levels are the ones the shipped catalog states for that model
// instead of a second table restating them here; a live snapshot's context
// window rides the offer and lands as the row's own cap.
func (m minimaxSignIn) Provision(ctx context.Context, env Env, offers []Offer, opts ProvisionOptions) ([]string, error) {
	if len(offers) == 0 {
		return nil, fmt.Errorf("no models chosen")
	}
	identity, region, ok := minimax.ParseProvider(m.provider)
	if !ok {
		return nil, fmt.Errorf("unknown MiniMax provider %q", m.provider)
	}
	base := minimax.InferenceBase(identity, region)
	ids := make([]string, 0, len(offers))
	for _, offer := range offers {
		// The sign-in owns the endpoint, the provider and the catalog entry
		// the model is filed under: a request body that names another host is
		// not this subscription's row to write.
		offer.Provider = m.provider
		offer.Subscription = m.provider
		offer.BaseURL = base
		offer.APIPath = appcfg.APIPathAnthropicMessages
		offer.CatalogProvider = minimaxCatalogProvider
		key := ""
		input := offerRowInput(offer, m.provider, &key)
		id, err := process.UpsertLLMModel(ctx, env.DB, input)
		if err != nil {
			return nil, fmt.Errorf("store %s/%s: %w", offer.Provider, offer.Model, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// RefreshKey has nothing to fetch: an M plan row holds no key.
func (m minimaxSignIn) RefreshKey(ctx context.Context, env Env, modelID string) error {
	return ErrNoKeyToRefresh
}

// Account names who the stored login belongs to. The Code grant's token is
// opaque, so the name is read from the account API the first time it is asked
// and remembered with the login; a login that already names somebody — and
// every CLI-grant login — is answered from the stored credential alone.
func (m minimaxSignIn) Account(ctx context.Context, env Env) (Account, bool, error) {
	name, err := minimaxAccountName(ctx, env.Home, m.provider)
	if err != nil || strings.TrimSpace(name) == "" {
		return Account{}, false, nil // no login, or one that names nobody
	}
	return Account{Name: strings.TrimSpace(name)}, true, nil
}

// Logout removes the stored login, and asks the account server to drop the
// refresh token as well. Revoking is best effort: the login this machine holds
// is what the user asked to remove, and a server that cannot be reached must not
// leave it behind.
func (m minimaxSignIn) Logout(ctx context.Context, env Env) error {
	api, err := minimaxNewAPI(m.provider, env.Home)
	if err != nil {
		return err
	}
	stored, loadErr := api.Load(ctx)
	if err := minimax.ClearStoredCredentials(ctx, env.Home, m.provider); err != nil {
		return err
	}
	if loadErr != nil {
		return nil
	}
	revokeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_ = minimaxRevoke(revokeCtx, stored.Identity, stored.Region, stored.RefreshToken)
	return nil
}

// Usage reports the plan's remaining allowance. found is false without a stored
// login; a vendor that answers badly returns the error, and a surface that shows
// no meter still shows the account.
func (m minimaxSignIn) Usage(ctx context.Context, env Env) (Usage, bool, error) {
	api, err := minimaxNewAPI(m.provider, env.Home)
	if err != nil {
		return Usage{}, false, err
	}
	if _, err := api.Load(ctx); err != nil {
		return Usage{}, false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	plan, err := api.FetchUsage(readCtx)
	if err != nil {
		return Usage{}, true, err
	}
	usage := Usage{Model: plan.Model}
	for _, window := range plan.Windows {
		kind := UsageInterval
		if window.Kind == minimax.UsageWeekly {
			kind = UsageWeekly
		}
		usage.Windows = append(usage.Windows, UsageWindow{
			Kind:             kind,
			RemainingPercent: window.RemainingPercent,
			Unlimited:        window.Unlimited,
			ResetsAt:         window.ResetsAt,
		})
	}
	return usage, true, nil
}

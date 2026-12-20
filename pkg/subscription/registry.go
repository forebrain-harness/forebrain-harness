// The subscription registry: the one list of sign-ins, and the contract every
// surface drives them through.
package subscription

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// Flow kinds a surface knows how to drive. A flow never opens a browser for
// the user: only a surface knows whether this machine is the one with their
// browser, so a surface that can opens AuthorizeURL itself and one that cannot
// shows it.
const (
	FlowBrowserCallback = "browser_callback" // open a URL; the redirect lands on a loopback server (TUI on the same machine)
	FlowPasteCallback   = "paste_callback"   // open a URL; paste back the address the browser ended on (ChatGPT on a remote gateway)
	FlowDeviceCode      = "device_code"      // show a user code and the verification URL, and poll while the user confirms it (OpenCode; Volcengine in plan 281)
)

// Subscription is one sign-in-backed model source. Every surface lists them
// from Registry() and drives them through this interface only.
type Subscription interface {
	ID() string
	Label() (en, zh string)
	// Flows lists the flow kinds this subscription supports, best first; a
	// surface picks the first one it can drive (the gateway cannot run a
	// loopback server for a remote browser, so it skips browser_callback).
	Flows() []string
	Probe(ctx context.Context, env Env) turn.SignInCheck
	Start(ctx context.Context, env Env, flow string) (Login, error)
	// Offers lists what a finished sign-in unlocks: one entry per model per
	// plan, each already carrying its endpoint.
	Offers(ctx context.Context, env Env) ([]Offer, error)
	// Provision writes the chosen offers as model rows (fetching any key the
	// plan needs) and returns their row ids, in input order.
	Provision(ctx context.Context, env Env, offers []Offer, opts ProvisionOptions) ([]string, error)
	// RefreshKey fetches the plan's key again for one row this subscription
	// wrote (the user rotated it in the provider's console) and stores it.
	// Login-backed subscriptions without keys return ErrNoKeyToRefresh.
	RefreshKey(ctx context.Context, env Env, modelID string) error
}

// Login is one running sign-in. A flow waits for a human in another window, so
// Start hands back this handle before the flow has finished; every answer it
// learns (the authorization URL, a device code) is readable while it runs, and
// the surface — never the flow — is what opens the browser.
type Login interface {
	AuthorizeURL() string
	UserCode() string                                // device_code only
	Submit(ctx context.Context, pasted string) error // paste_* only; error text is safe to show
	Wait(ctx context.Context) error                  // returns when signed in, failed, or ctx ends
	Cancel()
}

// DeviceCodeInfo is one device-code sign-in's whole display state: the page to
// open, the code to confirm, and the moment the console stops accepting that
// code. A field the flow has not learned yet is zero, and a flow the console
// publishes no expiry for leaves ExpiresAt zero rather than guessing one.
type DeviceCodeInfo struct {
	AuthorizeURL string
	UserCode     string
	ExpiresAt    time.Time
}

// DeviceCodeLogin is the optional capability of a login that can hand the whole
// snapshot over at once. A surface reads it instead of the two getters when it
// shows a countdown: read separately, a late URL and its deadline could be
// paired with each other's stale half, and a page repainted every second would
// do exactly that. The required Login methods stay as they are, so a plugin that
// cannot answer still signs in.
type DeviceCodeLogin interface {
	DeviceCodeInfo() DeviceCodeInfo
}

// OffersNote is the optional capability of explaining an empty Offers
// answer. Most sign-ins always list something; one whose Offers can
// legitimately come back empty as an answer — every model its plan meters
// has no quota left, or the account holds no plan it serves — implements
// this to say why, in a sentence a surface shows in place of the empty list.
// The pair is (en, zh), like Label; an empty pair leaves the surface's own
// wording. The answer is read locally from the stored sign-in and the
// snapshot a probe left behind: it makes no vendor call.
type OffersNote interface {
	OffersNote(ctx context.Context, env Env) (en, zh string)
}

// Offer is one model a finished sign-in can write: the model, the endpoint its
// requests go to, and the plan inside the subscription it belongs to.
type Offer struct {
	Subscription string // ID()
	Plan         string // "" | "coding-plan" | "agent-plan" | "coding-plan-team" | "agent-plan-team"
	PlanLabel    string // "Coding Plan" / "Agent Plan 团队" …
	Provider     string
	Model        string
	// Name is the vendor's display name for Model, when its listing carries
	// one: a surface shows it in place of the wire id, and "" falls back to
	// Model.
	Name string
	// PaidModel is the paid twin of a model the product sells at two rates (a
	// free tier and its paid twin): "" for a plain model. A surface shows the
	// pair as one row and never provisions PaidModel — requests reach it only
	// through the cap switch (PaidModel + AllowPaidSwitch).
	PaidModel string
	// AllowPaidSwitch is the product's own flag for that pair: requests may
	// fall back to PaidModel once the free tier's allowance is spent.
	AllowPaidSwitch bool
	BaseURL         string
	APIPath         string
	// CatalogProvider is the provider whose catalog entry describes this
	// model's official data, when the row the offer writes reads another
	// provider's entry: the MiniMax rows name "minimax", the provider their
	// models are filed under. It lands on the row as its catalog provider, and
	// a surface that asks the catalog about the model before the row exists
	// asks that entry. "" asks the row's own pair.
	CatalogProvider string
	ContextWindow   int64
	// Modalities is what the listing declared about the kinds of input the
	// model takes: the key is the kind, and a kind the listing said nothing
	// about stays absent from the map — so the row it writes claims nothing
	// about that kind, the catalog answers, and the gates fail open on a model
	// nobody characterized.
	//
	// One map carries every kind, so a modality this build has no field for
	// still travels.
	Modalities llm.Modalities
	Default    bool
	// Efforts are the thinking levels the listing offers, in wire order and
	// WITHOUT "none": turning thinking off is ReasoningOff, not a level (the
	// models page accepts only the numeric levels). nil means the listing named
	// none.
	Efforts []string
	// DefaultEffort is the level the listing marks as its default; "" when it
	// names none.
	DefaultEffort string
	// ReasoningOff is whether the listing offers a mode that turns thinking off
	// entirely; nil when it says nothing either way.
	ReasoningOff *bool
	// KeyRequired marks a plan whose row carries an API key the user pastes
	// from the vendor's console: the sign-in proves which plans the account
	// holds, and no public API reads their key back (Volcengine's personal
	// plans, plan 281). A surface asks for it before the write.
	KeyRequired bool
	// FromStaticList marks an offer a shipped table names instead of the
	// vendor's own listing, so the page can say the console is the authority.
	FromStaticList bool
	// MaxOutputTokens is the output budget the listing declares: how many
	// tokens the model answers with at most. 0 means the listing named no
	// budget, and the row asks for the one the catalog knows.
	MaxOutputTokens int64
	// SupportsToolCall says whether the model calls tools. A nil pointer
	// means the listing said nothing about it, which is not the same answer
	// as a false one: a model nobody characterized must not be shown as one
	// that cannot call tools.
	SupportsToolCall *bool
	// SupportsNativeWebSearch says whether the model searches the web
	// itself. A nil pointer means the listing said nothing.
	SupportsNativeWebSearch *bool
	// SupportsMidConversationSystem says whether the model takes a system
	// message in the middle of a conversation. A nil pointer means the
	// listing said nothing.
	SupportsMidConversationSystem *bool
	// SupportsJSONSchemaOutput says whether the model answers in a JSON
	// schema. A nil pointer means the listing said nothing.
	SupportsJSONSchemaOutput *bool
}

// ProvisionOptions carries the choices a key-backed plan needs. ChatGPT and
// OpenCode Go ignore it; Volcengine (plan 281) reads Key, and its key-pool
// errors answer the two ids.
type ProvisionOptions struct {
	// Key is the API key a plan takes from the user's clipboard, used for
	// every chosen offer that asks for one (Offer.KeyRequired). It is never
	// stored anywhere but the model row it writes, and never logged.
	Key string
	// KeyID picks one key when a plan's key pool holds several; empty means
	// "the only Active one" and fails with ErrKeyChoice when there are several.
	KeyID string
	// CreateKey consents to creating one key when the pool is empty.
	CreateKey bool
}

// Env is what a subscription reads and writes: the Forebrain Harness home the
// credentials live under, and the state database a model row goes into.
type Env struct {
	Home string
	DB   *sql.DB
}

// KeyCandidate is one key a plan's pool holds, as the user picks between them.
// Tail is the key's masked end, never the key.
type KeyCandidate struct {
	ID, Name, Tail string
}

// ErrKeyChoice carries the candidate keys when a plan's pool holds several
// active ones.
type ErrKeyChoice struct {
	Keys []KeyCandidate
}

func (e ErrKeyChoice) Error() string {
	names := make([]string, 0, len(e.Keys))
	for _, key := range e.Keys {
		names = append(names, key.Name)
	}
	return "this plan holds several keys (" + strings.Join(names, ", ") + "); choose one"
}

// ErrNoKey says the plan's pool is empty and creating one needs the user's
// consent (ProvisionOptions.CreateKey).
var ErrNoKey = errors.New("no API key in this plan's pool; creating one needs your consent")

// ErrNoKeyToRefresh is the answer for a sign-in-backed row: there is no key to
// fetch again, because the login is the credential.
var ErrNoKeyToRefresh = errors.New("this subscription has no stored key to refresh")

// ErrPlanKeyRequired says the plan's row needs an API key the user pastes: the
// sign-in proves the plan belongs to the account, and no public API returns the
// key itself (Volcengine's personal plans). Plan and PlanLabel name the plan in
// offers' own vocabulary so a surface can point at the group that asks.
type ErrPlanKeyRequired struct {
	Plan, PlanLabel string
	// ConsoleURL is where the user copies the key from, when the vendor
	// publishes one.
	ConsoleURL string
}

func (e ErrPlanKeyRequired) Error() string {
	label := e.PlanLabel
	if label == "" {
		label = e.Plan
	}
	return "the " + label + " plan needs an API key from the vendor's console"
}

// ErrKeyPasted is the answer for a row whose key the user pastes by hand: no
// API reads that key back, so refreshing it means pasting a fresh one.
var ErrKeyPasted = errors.New("this plan's key is pasted by hand; paste a new one from the console")

// The two errors a Login handle answers when it cannot take a pasted address:
// the flow has no callback to hand over, or it already ended.
var (
	errNoPasteCallback = errors.New("this sign-in has no callback to paste")
	errLoginEnded      = errors.New("this sign-in has already ended")
)

// pluginSubs holds the subscriptions local plugins registered at init
// (scripts/gen-subscription-plugins.sh bridges them in; they are never part of
// this repository). They surface exactly like the built-ins above.
var (
	pluginSubsMu sync.RWMutex
	pluginSubs   []Subscription
)

// Register installs a subscription plugin into the surface registry.
// Re-registering the same ID replaces the entry in place.
func Register(sub Subscription) {
	if sub == nil || strings.TrimSpace(sub.ID()) == "" {
		return
	}
	want := strings.ToLower(strings.TrimSpace(sub.ID()))
	pluginSubsMu.Lock()
	defer pluginSubsMu.Unlock()
	for i, existing := range pluginSubs {
		if existing.ID() == want {
			pluginSubs[i] = sub
			return
		}
	}
	pluginSubs = append(pluginSubs, sub)
}

// ResetPluginsForTest clears registered subscription plugins in tests.
func ResetPluginsForTest() {
	pluginSubsMu.Lock()
	pluginSubs = nil
	pluginSubsMu.Unlock()
}

// Registry is every subscription a surface offers, in display order: the
// built-ins first, then whatever local plugins registered. Only sign-ins are
// here: a provider a user connects with a pasted key belongs to the built-in
// provider registry (pkg/config).
func Registry() []Subscription {
	pluginSubsMu.RLock()
	defer pluginSubsMu.RUnlock()
	subs := make([]Subscription, 0, 3+len(pluginSubs)+len(minimaxSignIns))
	subs = append(subs, chatGPT{}, openCodeGo{}, volcengine{})
	subs = append(subs, minimaxSubscriptions()...)
	subs = append(subs, pluginSubs...)
	return subs
}

// ByID finds one subscription by the id a surface persisted (a model row's
// source, or a login the user resumed).
func ByID(id string) (Subscription, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, sub := range Registry() {
		if sub.ID() == want {
			return sub, true
		}
	}
	return nil, false
}

// login is the Login handle every flow returns. A flow runs in its own
// goroutine — it is waiting for a person — and reports what it learns here
// while the surface reads it.
type login struct {
	// manual is the channel a pasted callback goes into, nil for a flow that
	// has no callback to hand over (device code).
	manual chan openai.ManualCallback
	cancel context.CancelFunc
	// done is closed once the flow returned, so Wait, Submit and Cancel never
	// block on a flow that is over.
	done chan struct{}
	mu   sync.Mutex
	url  string
	code string
	// expires is when the console stops accepting the device code: the one
	// deadline the flow's own poll loop obeys, published here so a countdown
	// counts down to the same moment instead of one of its own.
	expires time.Time
	err     error
}

// startLogin runs one flow in the background and returns its handle. run
// reports what the flow learns through the handle; its error is Wait's answer,
// and ctx is the caller's: it bounds the whole sign-in, so a canceled request
// aborts the flow instead of leaving a listener and a goroutine behind.
func startLogin(ctx context.Context, manual chan openai.ManualCallback,
	run func(ctx context.Context, l *login) error) *login {
	flowCtx, cancel := context.WithCancel(ctx)
	l := &login{manual: manual, cancel: cancel, done: make(chan struct{})}
	go func() {
		// The cancel runs last so a flow that returned on its own releases
		// what its context held, the same way the caller's own defer would.
		defer close(l.done)
		defer cancel()
		err := run(flowCtx, l)
		l.mu.Lock()
		l.err = err
		l.mu.Unlock()
	}()
	return l
}

// setURL records the authorization URL. The flow calls it from its own
// goroutine as soon as the provider hands one over; a surface polls it to show
// the page's link.
func (l *login) setURL(url string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.url = url
}

// setUserCode records the device flow's short code.
func (l *login) setUserCode(code string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.code = code
}

// setDeviceCode publishes everything a device-code page shows, under the one
// lock that DeviceCodeInfo reads: the page cannot see a new address beside the
// previous step's code or deadline.
func (l *login) setDeviceCode(url, code string, expiresAt time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.url, l.code, l.expires = url, code, expiresAt
}

// DeviceCodeInfo is the snapshot a surface paints: one read, one consistent
// page.
func (l *login) DeviceCodeInfo() DeviceCodeInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return DeviceCodeInfo{AuthorizeURL: l.url, UserCode: l.code, ExpiresAt: l.expires}
}

// AuthorizeURL is the URL the user has to open, empty until the flow knows it.
// The flow hands it over rather than opening anything itself: only a surface
// sitting in front of the user can open a browser there, and one running
// remotely must show the link instead.
func (l *login) AuthorizeURL() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.url
}

// UserCode is the code a device flow asks the user to confirm, empty until the
// flow knows it and for every flow that does not use one.
func (l *login) UserCode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.code
}

// Submit hands over the address the browser ended on. The flow decides whether
// it belongs to this sign-in and answers through the reply: a rejected address
// leaves the login running, because the person who pasted it can try again.
func (l *login) Submit(ctx context.Context, pasted string) error {
	if l.manual == nil {
		return errNoPasteCallback
	}
	reply := make(chan error, 1)
	select {
	case l.manual <- openai.ManualCallback{URL: pasted, Reply: reply}:
	case <-l.done:
		return errLoginEnded
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-l.done:
		return errLoginEnded
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Wait blocks until the flow ends: signed in, failed, or the caller's own
// context ended. A context that ends here cancels the flow — a caller that
// stopped waiting must not leave a listener and a goroutine running for a
// sign-in nobody will finish.
func (l *login) Wait(ctx context.Context) error {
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

// Cancel stops the flow. It is safe to call more than once, and after the flow
// ended it changes nothing.
func (l *login) Cancel() { l.cancel() }

// offersFromRecords is the one projection of a subscription's model listing
// into offers: the row a surface writes names the API model, the endpoint comes
// from the subscription (its login decides it, never the user), and the
// capability data comes from the listing. Each kind of input travels with its
// own "known" flag — see turn.ModelRecord — so a listing that characterized
// none leaves every kind undeclared rather than answering "no" for it.
func offersFromRecords(subscription string, records []turn.ModelRecord, baseURL string) []Offer {
	offers := make([]Offer, 0, len(records))
	for _, record := range records {
		offers = append(offers, Offer{
			Subscription:  subscription,
			Provider:      record.Provider,
			Model:         record.APIModel,
			BaseURL:       baseURL,
			ContextWindow: record.ContextWindow,
			Modalities:    record.Modalities.Copy(),
			Default:       record.IsDefault,
			Efforts:       append([]string(nil), record.ReasoningEfforts...),
			DefaultEffort: strings.TrimSpace(record.DefaultReasoningEffort),
		})
	}
	return offers
}

// ProvisionRows writes offers as model rows written by source and returns their
// ids in input order. A login-backed row holds no key: the login is the
// credential, and stating an empty key is not the same as saying nothing — a
// key left on the row belongs to whatever provider used it before and, for
// OpenCode, it outranks the login. The capabilities the offer carries — the
// window and the image switch its listing declared — land on the row as its own
// caps, so a surface that reads the row (footer gauge, compaction budget, the
// model page) sees what the vendor said rather than a catalog guess — unless
// the home models.json names the model: its row is the layer over these caps
// (owner 2026-12-13). Local
// subscription plugins provision their chosen offers through it, so a plugin row
// lands in the table exactly like a built-in one.
func ProvisionRows(ctx context.Context, env Env, offers []Offer, source string) ([]string, error) {
	ids := make([]string, 0, len(offers))
	for _, offer := range offers {
		key := ""
		id, err := process.UpsertLLMModel(ctx, env.DB, offerRowInput(offer, source, &key))
		if err != nil {
			return nil, fmt.Errorf("store %s/%s: %w", offer.Provider, offer.Model, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// offerRowInput is the model-row write one offer means: its identity, the source
// that wrote it, the key this writer holds (a sign-in's is empty), the catalog
// provider its official data lives under, and the capabilities its listing
// declared. Every capability column follows one rule: a listing that said
// nothing writes nothing — a window left nil lets the catalog answer, and so
// does an input kind left undeclared, because "no" is an answer only a listing
// can give. A vendor list carrying ids alone, or a model id nothing local
// knows, therefore lands as unknown rather than as "no images", and the gates
// fail open on it. Every provisioning path builds its write here, so an
// offer's capabilities never depend on which subscription wrote it.
func offerRowInput(offer Offer, source string, key *string) process.LLMModelInput {
	input := process.LLMModelInput{
		Provider:   offer.Provider,
		Model:      offer.Model,
		BaseURL:    offer.BaseURL,
		APIPath:    offer.APIPath,
		APIKey:     key,
		Source:     source,
		SourcePlan: offer.Plan,
	}
	if named := strings.TrimSpace(offer.CatalogProvider); named != "" {
		input.CatalogProvider = &named
	}
	if offer.ContextWindow > 0 {
		window := offer.ContextWindow
		input.CapContextWindow = &window
	}
	// The output budget the listing declares is the model's own ceiling: it
	// wins over the catalog's, exactly as the window does. A listing that names
	// no budget writes nothing, so the catalog keeps answering — and an update
	// that names no budget keeps the budget the row already holds.
	if offer.MaxOutputTokens > 0 {
		maxOutput := offer.MaxOutputTokens
		input.CapMaxOutput = &maxOutput
	}
	// The offer's modality answers land on the row's own capability columns.
	// The store keeps one column per kind it knows (the schema fixes those
	// four), so this is where the map meets them: a kind the listing
	// characterized writes its answer, a kind it said nothing about leaves its
	// column empty for the catalog to answer.
	input.CapImages = offer.Modalities.Answer(llm.ModalityImage)
	input.CapPDF = offer.Modalities.Answer(llm.ModalityPDF)
	input.CapVideo = offer.Modalities.Answer(llm.ModalityVideo)
	input.CapAudio = offer.Modalities.Answer(llm.ModalityAudio)
	// The levels a listing names never include "none": that is the off switch,
	// which the host keeps in its own column (cap_reasoning_off) and renders as
	// "none" at the head of the levels. Splitting here means every producer — a
	// plugin's listing, a catalog-derived record — gets the same rule.
	levels, off := splitThinkingOff(offer.Efforts)
	if levels != nil {
		input.CapEfforts = &levels
	}
	switch {
	case offer.ReasoningOff != nil:
		value := *offer.ReasoningOff
		input.CapReasoningOff = &value
	case off:
		value := true
		input.CapReasoningOff = &value
	}
	defaultEffort := strings.TrimSpace(offer.DefaultEffort)
	input.CapDefaultEffort = &defaultEffort
	return input
}

// splitThinkingOff separates the levels a listing names from the off switch it
// may also name: "none" is not a level, and a listing that carries it says the
// model can turn thinking off. It returns the levels in listing order, or nil
// when the listing named none.
func splitThinkingOff(efforts []string) ([]string, bool) {
	if efforts == nil {
		return nil, false
	}
	levels := make([]string, 0, len(efforts))
	off := false
	for _, effort := range efforts {
		level := strings.ToLower(strings.TrimSpace(effort))
		if level == "none" {
			off = true
			continue
		}
		if level == "" {
			continue
		}
		levels = append(levels, level)
	}
	return levels, off
}

// provisionRows is the in-package spelling of ProvisionRows.
var provisionRows = ProvisionRows

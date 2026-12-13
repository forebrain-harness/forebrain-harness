// startplan.go is the ZCode Start Plan: a second plan on the same BigModel
// account, with its own endpoint, its own models and its own balance.
//
// It is a separate provider and a separate subscription, not a second plan
// inside the GLM Coding Plan: the inference endpoint, the credential, the
// model set and the quota semantics all differ. One browser authorization
// serves both — the credential the Start Plan spends is the ZCode session JWT
// plan 491 already stores — so the BigModel Start Plan shares the sign-in
// and the record with the Coding Plan. The Global Start Plan (Z.ai, plan 509)
// is a second subscription in this file's terms: the same machinery, serving
// its own account family, whose record lives in its own store.
//
// The requests are not signed: ZCode's own rule returns "no client request
// signing" for the Start Plan's access mode, so the transport carries the
// credential and the identity and nothing else.
package zcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/anthropic"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/google/uuid"
)

// The Start Plan's own facts.
const (
	// startPlanProviderID is the provider id a surface persists.
	startPlanProviderID = "zcode-start-plan"
	// startPlanLabel is the plan's display name.
	startPlanLabel = "ZCode Start Plan"
	// startPlanLabelZH is the plan's Chinese display name.
	startPlanLabelZH = "智谱 Start Plan"
	// startPlanInferenceEndpoint is the Anthropic-compatible endpoint the
	// plan's models answer on.
	startPlanInferenceEndpoint = "https://zcode.z.ai/api/v1/zcode-plan/anthropic"
	// startPlanInferencePath is the path the endpoint's display path names.
	startPlanInferencePath = config.APIPathAnthropicMessages
	// startPlanBalancePath is the billing balance endpoint.
	startPlanBalancePath = "/api/v1/zcode-plan/billing/balance"
	// startPlanBalanceTimeout bounds one balance read.
	startPlanBalanceTimeout = 15 * time.Second
	// startPlanBalanceBodyLimit caps a balance answer.
	startPlanBalanceBodyLimit = 1 << 20
	// startPlanDefaultModelID is the model the plan offers first.
	startPlanDefaultModelID = "GLM-5.4"
	// startPlanCatalogProvider is the provider whose catalog entry describes
	// these models' official data.
	startPlanCatalogProvider = "zhipuai"
	// startPlanClientKeyPlaceholder is the key the Anthropic client is built
	// with when no sign-in is stored yet.
	//
	// The client insists on a key: the credential travels in the transport,
	// which replaces the placeholder with the stored JWT before the request
	// goes out.
	startPlanClientKeyPlaceholder = "zcode-start-plan-client"
)

// startPlanFamily is one account family's Start Plan: what the surfaces
// call it, the sign-in it spends and the vendor rule that lists its models.
type startPlanFamily struct {
	providerID     string
	label, labelZH string
	account        zcodeAccount
	ruleID         string
}

// startPlanBigModel is the Start Plan on the BigModel account.
var startPlanBigModel = &startPlanFamily{
	providerID: startPlanProviderID, label: startPlanLabel, labelZH: startPlanLabelZH,
	account: bigModelAccount, ruleID: startPlanAccountProvider,
}

func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: startPlanProviderID, Label: startPlanLabel, LabelZH: startPlanLabelZH,
		Hint:        "Sign in with ZCode",
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     startPlanInferenceEndpoint,
			APIPath:     config.APIPathAnthropicMessages,
			ChoiceLabel: "Sign in with ZCode",
			Hint:        "Use the Start Plan your ZCode account holds",
		}},
	})
	llm.RegisterProviderFactory(startPlanProviderID, newStartPlanLLM)
	subscription.Register(startPlanSubscription{})
}

// newStartPlanLLM is the factory the run configuration calls for the
// BigModel Start Plan's model rows.
//
// The client is the Anthropic one, unchanged: the body mapping, the replayed
// thinking, the prompt caching, the tool calls and the stream parsing stay the
// ones this repository already has. Only the transport underneath it differs:
// it carries the JWT and no signature.
func newStartPlanLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	return newStartPlanLLMFor(req, startPlanBigModel)
}

// newStartPlanLLMFor is the factory for one family's Start Plan model row:
// the same Start Plan client, reading the family's own sign-in's record.
func newStartPlanLLMFor(req llm.ProviderLLMRequest, family *startPlanFamily) (llm.LLM, error) {
	root, err := home.Root()
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" {
		baseURL = startPlanInferenceEndpoint
	}
	effort := effortOf(req.ParamsJSON)
	maxTokens := int64(req.MaxOutputTokens)
	if maxTokens <= 0 {
		maxTokens = int64(llm.OutputTokenCap(req.Provider, req.Model, 0))
	}
	transport := newStartPlanTransport(root, nil, baseURL, maxTokens, effort, defaultModelEffort, family.account.store)
	// The SDK insists on a key, so the client is still built with a key:
	// the stored credential itself. The transport replaces that credential
	// with the stored JWT in Authorization on every request and removes the
	// SDK's key header — the official request sends none — so a re-login
	// takes effect without a rebuild.
	inner := anthropic.NewAgentLLMWithTransport(startPlanClientKey(root, family.account.store), baseURL, req.Model, maxTokens, transport, effort)
	return zcodeLLM{inner: inner}, nil
}

// startPlanClientKey is the key the Anthropic client is built with.
//
// It is the stored JWT when this machine holds one, and a placeholder when it
// does not: the transport reads the credential again on every request, so the
// client's own key is only the shape the SDK insists on.
func startPlanClientKey(root string, store credentialStore) string {
	creds, ok, err := store.load(context.Background(), nil, root)
	if err != nil || !ok || strings.TrimSpace(creds.JWT) == "" {
		return startPlanClientKeyPlaceholder
	}
	return creds.JWT
}

// The sign-in surface entry.
//
// The credential is the ZCode session JWT the one sign-in stores, and the
// models are the ones the Start Plan's own provider rule names.
var _ subscription.Subscription = startPlanSubscription{}

// startPlanSubscription is one Start Plan's sign-in. The zero value is the
// BigModel one; the Global one names its family.
type startPlanSubscription struct{ family *startPlanFamily }

// plan answers the family this subscription serves.
func (s startPlanSubscription) plan() *startPlanFamily {
	if s.family == nil {
		return startPlanBigModel
	}
	return s.family
}

// ID is the provider id a surface persists.
func (s startPlanSubscription) ID() string { return s.plan().providerID }

// Label is the name the sign-in list shows.
func (s startPlanSubscription) Label() (en, zh string) {
	plan := s.plan()
	return plan.label, plan.labelZH
}

// Flows lists the flow kinds this sign-in supports.
//
// The CLI flow shows an address the user confirms in the vendor's own page,
// so every surface drives it the one way it can.
func (s startPlanSubscription) Flows() []string {
	return []string{subscription.FlowDeviceCode}
}

// Probe answers how the sign-in stands.
//
// The probe asks the vendor once, with the JWT the sign-in already holds: a
// credential the vendor still accepts is usable, one it refuses is dead, and
// one it did not answer is unreachable.
func (s startPlanSubscription) Probe(ctx context.Context, env subscription.Env) turn.SignInCheck {
	plan := s.plan()
	creds, ok, err := plan.account.store.load(ctx, env.DB, env.Home)
	if err != nil {
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
	if !ok || strings.TrimSpace(creds.JWT) == "" {
		return turn.SignInCheck{State: turn.SignInMissing}
	}
	balance, err := fetchStartPlanBalance(ctx, env.Home, creds.JWT)
	switch {
	case err == nil:
		// The probe is the login wizard's first vendor read, so it is also
		// the moment the model snapshot is taken: the offers the wizard
		// shows after it are filtered by what this read saw.
		cacheStartPlanSnapshot(ctx, env, plan.account.store, creds, balance)
		return turn.SignInCheck{State: turn.SignInUsable}
	case errors.Is(err, ErrLoginRejected):
		return turn.SignInCheck{State: turn.SignInDead, Err: err}
	default:
		return turn.SignInCheck{State: turn.SignInUnreachable, Err: err}
	}
}

// Start begins the CLI sign-in.
//
// The BigModel family's Start Plan shares one browser authorization with the
// Coding Plan: a credential this machine already holds is reused instead of
// a second sign-in being started, and a machine with none runs the same flow
// the coding plan runs. The Global family reuses the record it stores under
// its own name — the vendor still accepting it is what makes it reusable.
//
// A credential the vendor refuses is not reused — the flow runs again, or a
// sign-in that ended could never be made once more.
func (s startPlanSubscription) Start(ctx context.Context, env subscription.Env, flow string) (subscription.Login, error) {
	plan := s.plan()
	if creds, ok, err := plan.account.store.load(ctx, env.DB, env.Home); err == nil && ok && strings.TrimSpace(creds.JWT) != "" {
		if balance, err := fetchStartPlanBalance(ctx, env.Home, creds.JWT); err == nil || !errors.Is(err, ErrLoginRejected) {
			if err == nil {
				// The stored credential answers: the balance read it took
				// is the model snapshot the offers after this sign-in
				// filter by.
				cacheStartPlanSnapshot(ctx, env, plan.account.store, creds, balance)
			}
			// The stored credential is the one this family's plan spends:
			// there is nothing to ask the browser for.
			return &startPlanStoredLogin{}, nil
		}
	}
	login, err := newLogin(ctx, env, plan.account)
	if err != nil {
		return nil, err
	}
	return &zcodeSubscriptionLogin{login: login, env: env}, nil
}

// startPlanStoredLogin is the login handle a stored credential answers.
//
// The sign-in is already done: the handle names no address, takes nothing to
// paste and ends at once.
type startPlanStoredLogin struct{}

// AuthorizeURL is empty: there is no address to open.
func (startPlanStoredLogin) AuthorizeURL() string { return "" }

// UserCode is empty: this flow confirms in the vendor's own page.
func (startPlanStoredLogin) UserCode() string { return "" }

// Submit answers that this sign-in takes nothing to paste.
func (startPlanStoredLogin) Submit(context.Context, string) error {
	return errors.New("this sign-in is confirmed in ZCode's own page; there is no address to paste")
}

// Wait ends at once: the credential is already stored.
func (startPlanStoredLogin) Wait(context.Context) error { return nil }

// Cancel does nothing: there is no flow to stop.
func (startPlanStoredLogin) Cancel() {}

// Account names the account the sign-in belongs to.
//
// The plan's own name and its end come from the last balance read, which the
// credential record caches; a machine that never read the balance names the
// account alone.
func (s startPlanSubscription) Account(ctx context.Context, env subscription.Env) (subscription.Account, bool, error) {
	creds, ok, err := s.plan().account.store.load(ctx, env.DB, env.Home)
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
	account := subscription.Account{Name: name}
	// A NoPlan snapshot names no plan: the account no longer holds one, and
	// an expired plan must not be shown as the current one (plan 500).
	if snapshot := creds.StartPlan; snapshot != nil && !snapshot.NoPlan {
		account.Detail = strings.TrimSpace(snapshot.Name)
		account.PlanExpiresAt = snapshot.ExpiresAt
	}
	return account, true, nil
}

// Logout removes this family's own record.
//
// For the BigModel family it removes the shared credential — the same record
// the GLM Coding Plan spends — because one browser authorization serves both
// plans: signing out of that Start Plan signs out of the coding plan too.
// The Global family's record is its own, and its sign-out removes that one
// alone.
func (s startPlanSubscription) Logout(ctx context.Context, env subscription.Env) error {
	return s.plan().account.store.clear(ctx, env.DB, env.Home)
}

// Offers lists the models the Start Plan offers.
//
// The listing is the vendor's own provider document resolved for the Start
// Plan's provider rule, and the shipped table is the fallback: a machine that
// cannot reach the vendor still sees the models the plan holds, marked as
// coming from the table. A model the plan meters but the account has no
// quota left for is not offered: the last balance read's snapshot is what
// tells them apart.
func (s startPlanSubscription) Offers(ctx context.Context, env subscription.Env) ([]subscription.Offer, error) {
	plan := s.plan()
	models := EffectiveStartPlanModels(ctx, env, plan)
	if len(models) == 0 {
		return nil, errors.New("zcode: the Start Plan's models could not be read; sign in again")
	}
	models = startPlanQuotedModels(ctx, env, plan.account.store, models)
	offers := make([]subscription.Offer, 0, len(models))
	for _, model := range models {
		offers = append(offers, startPlanOfferFor(plan, model))
	}
	return offers, nil
}

// startPlanQuotedModels keeps the models the plan still meters with quota.
//
// The snapshot is the last balance read's answer, read from the store the
// name asks for. A machine with no snapshot
// — none written yet, or a record from before the snapshot kept models —
// keeps the full list: nothing is known, so nothing is hidden. A NoPlan
// snapshot is an answer of its own (plan 500): the account holds no Start
// Plan, so there is nothing to offer. An empty result is an answer, not a
// failure: every quota the plan meters is spent.
func startPlanQuotedModels(ctx context.Context, env subscription.Env, store credentialStore, models []zcodeModel) []zcodeModel {
	creds, ok, err := store.load(ctx, env.DB, env.Home)
	if err != nil || !ok || creds.StartPlan == nil {
		return models
	}
	snapshot := creds.StartPlan
	if snapshot.NoPlan {
		return nil
	}
	if len(snapshot.Models) == 0 {
		return models
	}
	quoted := make([]zcodeModel, 0, len(models))
	for _, model := range models {
		if startPlanSnapshotCovers(snapshot, model.ID) {
			quoted = append(quoted, model)
		}
	}
	return quoted
}

// startPlanSnapshotCovers reports whether a snapshot holds a bucket with
// quota for one model: the bucket's display name or its capability names the
// model.
func startPlanSnapshotCovers(snapshot *zcodeStartPlanSnapshot, modelID string) bool {
	for _, model := range snapshot.Models {
		if model.Available <= 0 {
			continue
		}
		if strings.EqualFold(model.Model, modelID) || model.Capability == "model:"+strings.ToLower(modelID) {
			return true
		}
	}
	return false
}

// RowsBacked vouches for the model rows this subscription wrote (plan 500):
// whether the account may still spend on each, as the last balance read saw
// it. A machine with no sign-in, no snapshot, or a record from before the
// snapshot kept models cannot say — nothing it wrote is hidden. A NoPlan
// snapshot vouches for nothing: the account holds no Start Plan, so every
// row it wrote is out of quota until a new plan appears.
func (s startPlanSubscription) RowsBacked(ctx context.Context, env subscription.Env, rows []state.LLMModel) (map[string]bool, bool) {
	creds, ok, err := s.plan().account.store.load(ctx, env.DB, env.Home)
	if err != nil || !ok || creds.StartPlan == nil {
		return nil, false
	}
	snapshot := creds.StartPlan
	if !snapshot.NoPlan && len(snapshot.Models) == 0 {
		// A record written before the snapshot kept models: what the
		// account holds is unknown, so nothing is hidden.
		return nil, false
	}
	backed := make(map[string]bool, len(rows))
	for _, row := range rows {
		if snapshot.NoPlan {
			backed[strings.TrimSpace(row.ID)] = false
			continue
		}
		backed[strings.TrimSpace(row.ID)] = startPlanSnapshotCovers(snapshot, row.Model)
	}
	return backed, true
}

// startPlanOfferFor is one model's offer.
//
// The row is keyless: the sign-in is the credential, and the endpoint is the
// Start Plan's own Anthropic-compatible one.
func startPlanOfferFor(plan *startPlanFamily, model zcodeModel) subscription.Offer {
	return subscription.Offer{
		Subscription:                  plan.providerID,
		Plan:                          "start-plan",
		PlanLabel:                     plan.label,
		Provider:                      plan.providerID,
		Model:                         model.ID,
		BaseURL:                       startPlanInferenceEndpoint,
		APIPath:                       startPlanInferencePath,
		CatalogProvider:               startPlanCatalogProvider,
		ContextWindow:                 model.ContextWindow,
		Modalities:                    model.Modalities,
		Default:                       model.ID == startPlanDefaultModelID,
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
// The rows carry no key: the sign-in is the credential.
func (s startPlanSubscription) Provision(ctx context.Context, env subscription.Env, offers []subscription.Offer, opts subscription.ProvisionOptions) ([]string, error) {
	return subscription.ProvisionRows(ctx, env, offers, s.plan().providerID)
}

// RefreshKey answers that there is no key to fetch again.
//
// The sign-in is the credential: there is no key behind it.
func (startPlanSubscription) RefreshKey(ctx context.Context, env subscription.Env, modelID string) error {
	return subscription.ErrNoKeyToRefresh
}

// Usage reports the plan's remaining allowance: one balance per model, and
// nothing else.
//
// The sense of the share is the remaining one — the coding plan's percentage
// is the share used, and this one is not.
func (s startPlanSubscription) Usage(ctx context.Context, env subscription.Env) (subscription.Usage, bool, error) {
	store := s.plan().account.store
	creds, ok, err := store.load(ctx, env.DB, env.Home)
	if err != nil {
		return subscription.Usage{}, false, err
	}
	if !ok || strings.TrimSpace(creds.JWT) == "" {
		return subscription.Usage{}, false, nil
	}
	balance, err := fetchStartPlanBalance(ctx, env.Home, creds.JWT)
	if err != nil {
		return subscription.Usage{}, true, err
	}
	// The plan's name and its end are read locally from here on, so the
	// account line can name the plan without asking the vendor again.
	cacheStartPlanSnapshot(ctx, env, store, creds, balance)
	if !balance.HasPlan {
		// The account holds no current Start Plan: there is no meter to
		// paint, and that is not an error.
		return subscription.Usage{}, true, nil
	}
	return startPlanUsage(balance), true, nil
}

// The shell is a usage reader already, so the contract cannot drift from the
// one this phase ships.
var _ subscription.UsageReader = startPlanSubscription{}

// The shell vouches for the rows it wrote, so the pickers' quota rule reads
// the snapshot this subscription already keeps.
var _ subscription.RowBacker = startPlanSubscription{}

// --- the balance ------------------------------------------------------------

// startPlanEnvelope is the balance answer.
//
// The code is the vendor's own: a code that is not zero is a refusal, and the
// message beside it says why.
type startPlanEnvelope struct {
	Code json.RawMessage `json:"code"`
	Msg  string          `json:"msg"`
	Data struct {
		ServerTime int64             `json:"server_time"`
		Plans      []startPlanPlan   `json:"plans"`
		Balances   []startPlanBucket `json:"balances"`
	} `json:"data"`
}

// startPlanPlan is one plan the account holds.
type startPlanPlan struct {
	PlanID string `json:"plan_id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// StartsAt and EndsAt are unix seconds on the vendor's own clock.
	StartsAt int64 `json:"starts_at"`
	EndsAt   int64 `json:"ends_at"`
}

// startPlanBucket is one model's balance.
type startPlanBucket struct {
	EntitlementID string `json:"entitlement_id"`
	ShowName      string `json:"show_name"`
	Meter         string `json:"meter"`
	UnitType      string `json:"unit_type"`
	// Capabilities name what the bucket meters, each prefixed with what it
	// is ("model:GLM-5.4").
	Capabilities []string `json:"capabilities"`
	// The unit counts are pointers: a vendor that stated none of them
	// leaves the row without a share rather than inventing one.
	TotalUnits     *int64 `json:"total_units"`
	UsedUnits      *int64 `json:"used_units"`
	RemainingUnits *int64 `json:"remaining_units"`
	AvailableUnits *int64 `json:"available_units"`
	ReservedUnits  *int64 `json:"reserved_units"`
	// PeriodStart, PeriodEnd and ExpiresAt are unix seconds on the vendor's
	// own clock. ExpiresAt is the bucket's daily reset.
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	ExpiresAt   int64  `json:"expires_at"`
	BucketID    string `json:"bucket_id"`
	PlanID      string `json:"plan_id"`
	UserPlanID  string `json:"user_plan_id"`
}

// startPlanBalance is what one balance read answered.
type startPlanBalance struct {
	// ServerTime is the vendor's own clock, in unix seconds.
	ServerTime int64
	// Plan is the current Start Plan, when the account holds one.
	Plan startPlanPlan
	// HasPlan says the account holds a current Start Plan.
	HasPlan bool
	// Buckets are the per-model balances, in the order the vendor sent them.
	Buckets []startPlanBucket
}

// fetchStartPlanBalance reads the plan's balance.
//
// The credential is the ZCode session JWT, sent as a Bearer credential; the
// call has no body, is bounded by its own timeout, follows no redirect and
// reads a bounded answer. It carries this install's device id beside the
// credential, because the vendor refuses a Start Plan call without one.
func fetchStartPlanBalance(ctx context.Context, home, jwt string) (startPlanBalance, error) {
	mid, err := deviceMid(home)
	if err != nil {
		return startPlanBalance{}, err
	}
	endpoint := zcodeBaseURL + startPlanBalancePath + "?app_version=" + protocolVersion
	header := http.Header{}
	header.Set(headerAuthorization, "Bearer "+jwt)
	header.Set(headerDeviceMid, mid)
	status, payload, err := doZCode(ctx, startPlanBalanceTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            endpoint,
		header:         header,
		credentialHost: hostOf(zcodeBaseURL),
		limit:          startPlanBalanceBodyLimit,
	})
	if err != nil {
		return startPlanBalance{}, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return startPlanBalance{}, fmt.Errorf("%w: the balance was refused", ErrLoginRejected)
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return startPlanBalance{}, fmt.Errorf("%w: the balance could not be read", ErrVendorTransient)
		}
		return startPlanBalance{}, fmt.Errorf("%w: the balance could not be read", ErrLoginRejected)
	}
	var envelope startPlanEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return startPlanBalance{}, fmt.Errorf("%w: the balance answer is not an envelope", ErrMalformedResponse)
	}
	if code := envelopeCodeOf(envelope.Code, true); code.present {
		if !code.acceptable || code.value != 0 {
			return startPlanBalance{}, fmt.Errorf("%w: the balance was refused (code %d): %s",
				ErrLoginRejected, code.value, strings.TrimSpace(envelope.Msg))
		}
	}
	balance := startPlanBalance{
		ServerTime: envelope.Data.ServerTime,
		Buckets:    envelope.Data.Balances,
	}
	plan, has := selectStartPlan(envelope.Data.Plans, envelope.Data.ServerTime)
	balance.Plan = plan
	balance.HasPlan = has
	return balance, nil
}

// selectStartPlan answers the account's current Start Plan.
//
// The plan is the active one whose id or name names the Start Plan; a plan
// that ended at or before the vendor's own clock has expired, and an account
// that holds no such plan holds no Start Plan at all — which is an answer, not
// a failure.
func selectStartPlan(plans []startPlanPlan, serverTime int64) (startPlanPlan, bool) {
	for _, plan := range plans {
		if !strings.EqualFold(strings.TrimSpace(plan.Status), "active") {
			continue
		}
		if !namesStartPlan(plan.PlanID) && !namesStartPlan(plan.Name) {
			continue
		}
		if plan.EndsAt > 0 && serverTime > 0 && plan.EndsAt <= serverTime {
			// The plan ended: it is not the current one.
			continue
		}
		return plan, true
	}
	return startPlanPlan{}, false
}

// namesStartPlan reports whether a plan's id or name names the Start Plan.
func namesStartPlan(value string) bool {
	lowered := strings.ToLower(strings.TrimSpace(value))
	return strings.Contains(lowered, "start-plan") || strings.Contains(lowered, "start plan")
}

// startPlanUsage turns the balance into the shared per-model usage.
//
// The buckets keep the order the vendor sent them in.
func startPlanUsage(balance startPlanBalance) subscription.Usage {
	usage := subscription.Usage{}
	for _, bucket := range balance.Buckets {
		usage.Models = append(usage.Models, modelUsageFromBucket(bucket))
	}
	return usage
}

// modelUsageFromBucket is one bucket as one model's balance.
func modelUsageFromBucket(bucket startPlanBucket) subscription.ModelUsage {
	entry := subscription.ModelUsage{
		Model: bucketModelID(bucket),
		Name:  strings.TrimSpace(bucket.ShowName),
	}
	if bucket.RemainingUnits != nil {
		entry.RemainingUnits = bucket.RemainingUnits
	}
	if bucket.TotalUnits != nil {
		entry.TotalUnits = bucket.TotalUnits
	}
	if share := remainingShare(bucket.RemainingUnits, bucket.TotalUnits); share != nil {
		entry.RemainingPercent = share
	}
	if bucket.ExpiresAt > 0 {
		entry.ResetsAt = unixTime(bucket.ExpiresAt)
	}
	return entry
}

// bucketModelID is the model a bucket meters.
//
// The bucket names it in its capabilities ("model:GLM-5.4"); a bucket that
// names no model falls back to its own display name.
func bucketModelID(bucket startPlanBucket) string {
	for _, capability := range bucket.Capabilities {
		trimmed := strings.TrimSpace(capability)
		if strings.HasPrefix(strings.ToLower(trimmed), "model:") {
			return strings.TrimSpace(trimmed[len("model:"):])
		}
	}
	return strings.TrimSpace(bucket.ShowName)
}

// remainingShare is the share of the allowance a model still has.
//
// The sense is the remaining one: a bucket that states what is left of its
// total states what is left. A bucket with no total states no share.
func remainingShare(remaining, total *int64) *int {
	if remaining == nil || total == nil || *total <= 0 {
		return nil
	}
	share := int(math.Round(float64(*remaining) / float64(*total) * 100))
	if share < 0 {
		share = 0
	}
	if share > 100 {
		share = 100
	}
	return &share
}

// cacheStartPlanSnapshot writes the plan the balance read found into the
// family's own credential record.
//
// The snapshot is display-only, so a write that loses to a newer sign-in is
// not a failure: the numbers a surface shows always come from a live read.
// The models it keeps are not display-only — Offers filters by them — but a
// record that loses to a newer sign-in only leaves the full list behind,
// which is the documented fallback.
func cacheStartPlanSnapshot(ctx context.Context, env subscription.Env, store credentialStore, creds zcodeCredential, balance startPlanBalance) {
	if !balance.HasPlan {
		// The read succeeded and found no Start Plan: the account's plan is
		// gone (expired, removed), and that is a fact worth recording — it
		// takes the rows this subscription wrote off the pickers (plan 500)
		// and stops the account line naming an expired plan as the current
		// one. The record carries no plan fields, because there is no plan;
		// one that already says so costs no write. The models it replaced
		// are gone with it: an account without a plan has no buckets.
		if current := creds.StartPlan; current != nil && current.NoPlan {
			return
		}
		creds.StartPlan = &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: time.Now().UTC()}
		_, _ = store.store(ctx, env.DB, env.Home, creds)
		return
	}
	snapshot := &zcodeStartPlanSnapshot{
		Name:      strings.TrimSpace(balance.Plan.Name),
		ExpiresAt: unixTime(balance.Plan.EndsAt),
		SeenAt:    time.Now().UTC(),
		Models:    startPlanSnapshotModels(balance.Buckets),
	}
	if current := creds.StartPlan; current != nil &&
		current.Name == snapshot.Name && current.ExpiresAt.Equal(snapshot.ExpiresAt) &&
		maps.Equal(startPlanQuotaSet(current.Models), startPlanQuotaSet(snapshot.Models)) {
		// Nothing changed: the record already says this. Numbers moving
		// inside the buckets are not a change — only a model gaining or
		// losing its quota is one worth a credential write.
		return
	}
	creds.StartPlan = snapshot
	_, _ = store.store(ctx, env.DB, env.Home, creds)
}

// startPlanSnapshotModels is one bucket per model the plan meters, in the
// order the vendor sent them: no filtering, no sorting.
func startPlanSnapshotModels(buckets []startPlanBucket) []zcodeStartPlanModel {
	models := make([]zcodeStartPlanModel, 0, len(buckets))
	for _, bucket := range buckets {
		models = append(models, zcodeStartPlanModel{
			Model:      strings.TrimSpace(bucket.ShowName),
			Capability: startPlanBucketCapability(bucket),
			Available:  bucketAvailableUnits(bucket),
		})
	}
	return models
}

// startPlanBucketCapability is what the bucket meters, as the vendor spells
// it ("model:glm-5.4"); empty when it names no model.
func startPlanBucketCapability(bucket startPlanBucket) string {
	for _, capability := range bucket.Capabilities {
		trimmed := strings.TrimSpace(capability)
		if strings.HasPrefix(strings.ToLower(trimmed), "model:") {
			return trimmed
		}
	}
	return ""
}

// bucketAvailableUnits is what the account may still spend of one bucket:
// available_units, or remaining_units when the vendor stated no available
// one; 0 when it stated neither.
func bucketAvailableUnits(bucket startPlanBucket) int64 {
	if bucket.AvailableUnits != nil {
		return *bucket.AvailableUnits
	}
	if bucket.RemainingUnits != nil {
		return *bucket.RemainingUnits
	}
	return 0
}

// startPlanQuotaSet is the names of the models a snapshot keeps with quota.
func startPlanQuotaSet(models []zcodeStartPlanModel) map[string]bool {
	set := make(map[string]bool, len(models))
	for _, model := range models {
		if model.Available > 0 {
			set[model.Model] = true
		}
	}
	return set
}

// --- the install's device id ------------------------------------------------

// The device id ZCode's own source headers carry, and the file it lives in.
const (
	// headerDeviceMid is the header the vendor reads the install's device
	// id from. Only the plan's balance read carries it; the inference
	// request names the device inside metadata.user_id instead.
	headerDeviceMid = "X-Device-Mid"
	// deviceFileName is the file the id lives in, beside the credential.
	//
	// It is a file of its own on purpose: the credential record is removed
	// by a sign-out, and an install keeps one device id for good.
	deviceFileName = "zcode-device.json"
)

// zcodeDevice is this install's own device id.
type zcodeDevice struct {
	// DeviceMid is the id the vendor reads. It names this install, not the
	// account: it is not a credential, and it never appears in a log or in
	// an error.
	DeviceMid string `json:"device_mid"`
}

// deviceMid answers this install's device id, making one the first time it is
// asked.
//
// The id is read on every call rather than kept in memory: an install that
// had none when a transport was built answers with the one it made, and two
// processes of one install answer with the same id. A file another process
// wrote wins over the one this process just made, so an install keeps one id.
func deviceMid(home string) (string, error) {
	path := filepath.Join(home, deviceFileName)
	if id, ok := readDeviceMid(path); ok {
		return id, nil
	}
	made := uuid.NewString()
	if err := writeDeviceMid(path, made); err != nil {
		// The error carries no id: the id is never printed anywhere.
		return "", err
	}
	if stored, ok := readDeviceMid(path); ok {
		return stored, nil
	}
	return made, nil
}

// readDeviceMid reads the stored id. A file that is not there, or not one this
// build reads, answers no id: the caller makes a new one.
func readDeviceMid(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var stored zcodeDevice
	if err := json.Unmarshal(raw, &stored); err != nil {
		return "", false
	}
	id := strings.TrimSpace(stored.DeviceMid)
	return id, id != ""
}

// writeDeviceMid stores the id through a unique temporary sibling and a
// rename, so a reader never sees half an id and two processes never share one
// temporary name.
func writeDeviceMid(path, id string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(zcodeDevice{DeviceMid: id})
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".zcode-device-*.json")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer func() {
		// A rename that never happened must not leave the temporary behind.
		_ = os.Remove(name)
	}()
	if _, err := temporary.Write(raw); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

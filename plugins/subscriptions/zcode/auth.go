// auth.go implements the CLI sign-in, the credential store it writes to, and
// the project access token it derives from that sign-in.
//
// The flow is the one ZCode 4.2.0's own CLI speaks: a polling OAuth against
// zcode.z.ai, then a project access token derived from the BigModel business
// token the poll hands back. Nothing here reads ZCode's own credential store,
// its certificate authority or its local proxy — Forebrain performs its own
// sign-in and keeps its own record. The Global account family (Z.ai) walks
// the same polling OAuth for the vendor's other provider name, and its
// record lives in its own store: each family's record answers for itself
// alone.
package zcode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// The knobs a test moves: the timeouts, the poll interval, the pause between
// a failed refresh and its second try, and the margin a project access token
// is refreshed early by.
var (
	// oauthTimeout bounds one OAuth call.
	oauthTimeout = 30 * time.Second
	// oauthPollInterval is the wait between two polls when the server names
	// no interval of its own.
	oauthPollInterval = 2 * time.Second
	// bigModelTimeout bounds one BigModel call.
	bigModelTimeout = 20 * time.Second
	// patRetryDelay is the pause before the second try after a transient
	// failure. It is a separate layer from the two immediate attempts the
	// issuance itself makes.
	patRetryDelay = 5 * time.Second
	// patRefreshMargin is how early a project access token is refreshed:
	// two minutes before it expires.
	patRefreshMargin = 120 * time.Second
	// patRefreshJitter is the extra random margin (0..60 seconds) on top of
	// patRefreshMargin, so two callers do not refresh at the same instant.
	patRefreshJitter = 60 * time.Second
)

// zcodeUser is the account's public display fields. No secret lives here:
// this is what a surface may show.
type zcodeUser struct {
	UserID string `json:"user_id,omitempty"`
	Name   string `json:"name,omitempty"`
}

// zcodeCredential is the stored sign-in.
//
// The secrets live here and nowhere else: a surface reads the public fields,
// and no error text ever carries a token.
type zcodeCredential struct {
	// Version is the record's format version.
	Version int `json:"version"`
	// JWT is the ZCode token the CLI configuration and the client
	// configuration endpoint answer for.
	JWT string `json:"jwt,omitempty"`
	// BusinessToken is the BigModel business token the project access token
	// is derived from.
	BusinessToken string `json:"business_token,omitempty"`
	// BusinessRefreshToken is the refresh token the vendor handed back. It
	// is stored, not spent: this ZCode version carries no exchange
	// implementation, so a rejected business token means a new sign-in.
	BusinessRefreshToken string `json:"business_refresh_token,omitempty"`
	// User is the account's public display fields.
	User zcodeUser `json:"user,omitempty"`
	// Org and Project name the organization and project the access token
	// was derived from.
	Org     string `json:"org,omitempty"`
	Project string `json:"project,omitempty"`
	// APIKeyID is the project API key the access token was minted for.
	APIKeyID string `json:"api_key_id,omitempty"`
	// PAT is the project access token itself.
	PAT string `json:"pat,omitempty"`
	// PATExpiresAt is when the project access token expires, computed from
	// the issuance's own start plus the lifetime the vendor stated.
	PATExpiresAt time.Time `json:"pat_expires_at,omitempty"`
	// PATFingerprint is the token's SHA256: enough to recognize a token
	// without carrying it, and enough to tell a rejected one from a
	// replacement.
	PATFingerprint string `json:"pat_fingerprint,omitempty"`
	// StartPlan is the Start Plan the account holds, as the last balance
	// read saw it. It is display-only — the account line names the plan and
	// its end, and the numbers a surface shows always come from a live
	// read.
	StartPlan *zcodeStartPlanSnapshot `json:"start_plan,omitempty"`
	// UpdatedAt is when this record was written. The newer record wins.
	UpdatedAt time.Time `json:"updated_at"`
}

// zcodeStartPlanSnapshot is the Start Plan, as one balance read saw it.
//
// The plan's name and its end are known only after a live read, while an
// account is read locally, so the snapshot is what lets the account line name
// the plan without asking the vendor. The models it keeps are the same
// read's answer: which of the plan's models the account still has quota for,
// the list a surface filters its model offers by.
type zcodeStartPlanSnapshot struct {
	// Name is the plan's own name, as the vendor spells it.
	Name string `json:"name,omitempty"`
	// ExpiresAt is when the plan ends.
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	// SeenAt is when this build read the plan.
	SeenAt time.Time `json:"seen_at"`
	// NoPlan says the last successful read found the account holding no
	// Start Plan at all (plan 500): the plan expired or is gone. The record
	// then names no plan and keeps no models — there is no plan to describe
	// — and the rows this subscription wrote leave the pickers until a new
	// plan appears.
	NoPlan bool `json:"no_plan,omitempty"`
	// Models are the plan's buckets, one per model the plan meters, as
	// the last balance read saw them.
	Models []zcodeStartPlanModel `json:"models,omitempty"`
}

// zcodeStartPlanModel is one model's bucket as the snapshot keeps it.
type zcodeStartPlanModel struct {
	// Model is the vendor's own display name of the bucket.
	Model string `json:"model"`
	// Capability is what the bucket meters, as the vendor spells it
	// ("model:glm-5.4").
	Capability string `json:"capability,omitempty"`
	// Available is what the account may still spend: available_units,
	// or remaining_units when the vendor stated no available one; 0 when
	// it stated neither.
	Available int64 `json:"available"`
}

// credentialVersion is the format version this build writes.
const credentialVersion = 1

// credentialStore is where one sign-in's record lives: its section in the
// state store and its file under the Forebrain home.
//
// The BigModel sign-in and the Z.ai one are two stores, so one account
// family's sign-in never answers for the other's.
type credentialStore struct {
	section string
	file    string
}

// path is the file the record also lives in under the Forebrain home.
func (s credentialStore) path(home string) string { return filepath.Join(home, s.file) }

// bigModelStore is the BigModel sign-in's store: one browser authorization
// serves the GLM Coding Plan and its Start Plan, and both read it here.
var bigModelStore = credentialStore{section: "auth.zcode", file: "zcode.json"}

// path is the file the BigModel sign-in also lives in (the run-time
// transport has no state handle), and the path the shared credential lock is
// keyed on.
func credentialPath(home string) string { return bigModelStore.path(home) }

// load reads the stored sign-in.
//
// Both homes it can live in — the state store and the credential file — may
// hold one, and the fresher wins. A side that is there but unreadable is a
// typed failure, not a reason to write over it: silently dropping the other
// side would destroy a sign-in nobody asked to lose.
func (s credentialStore) load(ctx context.Context, db *sql.DB, home string) (zcodeCredential, bool, error) {
	var stored, filed zcodeCredential
	var haveStored, haveFiled bool
	if db != nil {
		raw, err := (&state.ConfigStore{DB: db}).LoadCredential(ctx, s.section)
		if err != nil {
			return zcodeCredential{}, false, err
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &stored); err != nil {
				return zcodeCredential{}, false, fmt.Errorf("%w: the stored sign-in is not readable", ErrMalformedResponse)
			}
			haveStored = true
		}
	}
	if raw, err := os.ReadFile(s.path(home)); err == nil {
		if err := json.Unmarshal(raw, &filed); err != nil {
			return zcodeCredential{}, false, fmt.Errorf("%w: the sign-in file is not readable", ErrMalformedResponse)
		}
		haveFiled = true
	} else if !os.IsNotExist(err) {
		return zcodeCredential{}, false, err
	}
	switch {
	case haveStored && haveFiled:
		if filed.UpdatedAt.After(stored.UpdatedAt) {
			return filed, true, nil
		}
		return stored, true, nil
	case haveStored:
		return stored, true, nil
	case haveFiled:
		return filed, true, nil
	}
	return zcodeCredential{}, false, nil
}

// save writes the sign-in to both places load reads — a nil DB leaves only
// the credential file, which holds secrets and is therefore 0600.
//
// The file is replaced through a unique temporary sibling and a rename, so a
// reader never sees half a sign-in and two processes never share one
// temporary name.
func (s credentialStore) save(ctx context.Context, db *sql.DB, home string, creds zcodeCredential) error {
	creds.Version = credentialVersion
	if creds.UpdatedAt.IsZero() {
		creds.UpdatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, s.section, raw); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	path := s.path(home)
	temporary, err := os.CreateTemp(home, ".zcode-*.json")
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
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// clear removes the stored sign-in from both places. It removes Forebrain's
// own record and nothing else: ZCode's own credential store is never read
// and never written.
func (s credentialStore) clear(ctx context.Context, db *sql.DB, home string) error {
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, s.section, nil); err != nil {
			return err
		}
	}
	if err := os.Remove(s.path(home)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// store writes the sign-in only while the stored one is not newer.
//
// Another process may have signed in while this one was talking to the
// vendor: that newer sign-in wins, and a late result is dropped rather than
// written over it. A newer sign-in for a different account is dropped the
// same way — the late result belongs to the account that just went away.
//
// It answers whether the record was written.
func (s credentialStore) store(ctx context.Context, db *sql.DB, home string, creds zcodeCredential) (bool, error) {
	current, ok, err := s.load(ctx, db, home)
	if err != nil {
		return false, err
	}
	if ok {
		if current.UpdatedAt.After(creds.UpdatedAt) {
			return false, nil
		}
		if !sameAccount(current, creds) {
			return false, nil
		}
	}
	if err := s.save(ctx, db, home, creds); err != nil {
		return false, err
	}
	return true, nil
}

// The BigModel sign-in's names. Every Coding Plan path reads that store and
// no other, so they answer it directly.
func loadCredentials(ctx context.Context, db *sql.DB, home string) (zcodeCredential, bool, error) {
	return bigModelStore.load(ctx, db, home)
}

// clearCredentials removes the BigModel sign-in's stored record.
func clearCredentials(ctx context.Context, db *sql.DB, home string) error {
	return bigModelStore.clear(ctx, db, home)
}

// storeCredentials writes the BigModel sign-in's record.
func storeCredentials(ctx context.Context, db *sql.DB, home string, creds zcodeCredential) (bool, error) {
	return bigModelStore.store(ctx, db, home, creds)
}

// The package-level save is not kept: after this step nothing in production
// calls it (only the test helper storeCredential did, and that helper now
// calls bigModelStore.save directly).

// --- the account families ---------------------------------------------------

// zcodeAccount is one account family: the name the vendor's sign-in takes
// for it, and the store its sign-in is kept in.
type zcodeAccount struct {
	// oauthProvider is the vendor's own name of the login, the value the
	// sign-in flow is started for ("bigmodel", "zai").
	oauthProvider string
	// store is where the sign-in lives.
	store credentialStore
}

// keepsBusinessToken says whether the family's ready answer carries a token
// this build spends and therefore stores. Only the BigModel one does: its
// project access token is derived from it. The Z.ai answer carries an OAuth
// access token the official desktop client swaps for an api.z.ai business
// token; the Start Plan spends neither, so none is read and none is kept.
func (a zcodeAccount) keepsBusinessToken() bool {
	return a.oauthProvider == bigModelAccount.oauthProvider
}

var (
	// bigModelAccount is the BigModel (China) account family.
	bigModelAccount = zcodeAccount{oauthProvider: "bigmodel", store: bigModelStore}
	// zaiAccount is the Z.ai (Global) account family: the one ZCode's login
	// screen reaches through "Switch to Global", whose authorize page is
	// chat.z.ai's.
	zaiAccount = zcodeAccount{oauthProvider: "zai", store: credentialStore{section: "auth.zcode-global", file: "zcode-global.json"}}
)

// sameAccount reports whether two records belong to the same account. A
// record that names no account matches any other: an account the vendor did
// not name is no reason to refuse a write.
func sameAccount(a, b zcodeCredential) bool {
	if a.User.UserID == "" || b.User.UserID == "" {
		return true
	}
	return a.User.UserID == b.User.UserID
}

// fingerprint is the SHA256 of a secret, hex-encoded. It recognizes a token
// without carrying it.
func fingerprint(secret string) string {
	if secret == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// --- the CLI sign-in --------------------------------------------------------

// zcodeLogin is one running CLI sign-in.
//
// The surface shows the authorize URL while it runs, waits for the sign-in to
// finish, and may cancel it. Nothing here starts a goroutine: Wait polls in
// the caller's own goroutine, so no timer and no request outlives it.
type zcodeLogin struct {
	mu sync.Mutex
	// url is the address the person has to open.
	url string
	// err is the outcome of the wait, kept so a second Wait answers the
	// same thing instead of starting a second sign-in.
	err error
	// waited says the flow already ran.
	waited bool
	// cancel ends the flow and every request it makes.
	cancel context.CancelFunc
	// flowCtx is the flow's own context: it ends when the flow is
	// cancelled, whether or not anybody is waiting for it.
	flowCtx context.Context
	// account is the family this sign-in belongs to: the provider name the
	// flow was started for, and the store its record lands in.
	account zcodeAccount

	flowID   string
	secret   string
	interval time.Duration
	// lifetime is how long the vendor says the flow lives, measured on the
	// vendor's own clock.
	lifetime time.Duration
}

// NewLogin starts one CLI sign-in and answers the handle the surface shows.
//
// The authorize URL is known as soon as this returns: the flow hands it over
// rather than opening a browser itself, because only a surface sitting in
// front of the person can open one. The BigModel family is the sign-in the
// Coding Plan and its Start Plan speak.
func NewLogin(ctx context.Context, env subscription.Env) (*zcodeLogin, error) {
	return newLogin(ctx, env, bigModelAccount)
}

// newLogin starts one sign-in for the given account family.
func newLogin(ctx context.Context, env subscription.Env, account zcodeAccount) (*zcodeLogin, error) {
	secret, err := newPollSecret()
	if err != nil {
		return nil, err
	}
	// The flow outlives the request that started it — the person signs in in
	// another window — and ends when the surface cancels it or waits for it.
	flowCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	login := &zcodeLogin{cancel: cancel, flowCtx: flowCtx, account: account}
	init, err := requestOAuthInit(flowCtx, secret, account.oauthProvider)
	if err != nil {
		cancel()
		return nil, err
	}
	login.url = init.authorizeURL
	login.flowID = init.flowID
	login.secret = secret
	login.interval = init.pollInterval
	login.lifetime = init.lifetime
	return login, nil
}

// AuthorizeURL is the address the person has to open.
func (l *zcodeLogin) AuthorizeURL() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.url
}

// Cancel ends the flow and every request it makes. It is safe to call after
// the flow ended, and safe to call twice.
func (l *zcodeLogin) Cancel() {
	l.mu.Lock()
	cancel := l.cancel
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait polls until the sign-in finished, failed or ran out of time, and stores
// the result.
//
// The flow is bounded by the earlier of the caller's deadline and the
// vendor's own expiry, and every wait between two polls is cancellable.
func (l *zcodeLogin) Wait(ctx context.Context, env subscription.Env) error {
	l.mu.Lock()
	if l.waited {
		err := l.err
		l.mu.Unlock()
		return err
	}
	l.waited = true
	l.mu.Unlock()

	err := l.wait(ctx, env)
	l.mu.Lock()
	l.err = err
	l.mu.Unlock()
	// The flow's context holds a timer and a cancel: releasing it here is
	// what keeps neither alive past the wait.
	l.cancel()
	return err
}

// wait is the poll loop.
func (l *zcodeLogin) wait(ctx context.Context, env subscription.Env) error {
	// The wait ends when the caller's context ends or when the flow is
	// cancelled. The two are merged here, so a cancelled flow stops the
	// request in flight as well as the wait between two polls.
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(l.flowCtx, cancel)
	defer stop()

	deadline := time.Now().Add(l.lifetime)
	if caller, ok := ctx.Deadline(); ok && caller.Before(deadline) {
		deadline = caller
	}
	for {
		if err := waitCtx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w: the sign-in ran out of time", ErrLoginRejected)
		}
		result, status, err := oauthPoll(waitCtx, l.secret, l.flowID, l.account)
		switch {
		case err != nil && errors.Is(err, ErrVendorTransient), err != nil && retryableStatus(status):
			// The vendor is unreachable or busy: try again until the
			// deadline says otherwise.
			if !l.sleep(waitCtx, l.interval) {
				return waitCtx.Err()
			}
			continue
		case err != nil:
			return err
		}
		switch result.status {
		case "ready":
			creds, err := result.credentials(time.Now().UTC(), l.account)
			if err != nil {
				return err
			}
			// A finished sign-in is the newest sign-in there is, whoever it
			// belongs to: it replaces the stored record outright, even when
			// the stored one names another account (switching accounts runs
			// this flow), and the old account's plan snapshot goes with it.
			if err := l.account.store.save(ctx, env.DB, env.Home, creds); err != nil {
				return err
			}
			return nil
		case "failed":
			return fmt.Errorf("%w: the sign-in was declined", ErrLoginRejected)
		default:
			// Still pending: wait the interval the vendor asked for.
			if !l.sleep(waitCtx, l.interval) {
				return waitCtx.Err()
			}
		}
	}
}

// sleep waits for the given duration or until the flow is cancelled or the
// caller's context ends. It answers whether the wait completed.
func (l *zcodeLogin) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = oauthPollInterval
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// oauthInit is what one sign-in flow begins with.
type oauthInit struct {
	flowID       string
	authorizeURL string
	lifetime     time.Duration
	pollInterval time.Duration
}

// requestOAuthInit asks the vendor for one sign-in flow.
//
// The polling secret is a random value this machine generated: it is not a
// user credential, and the vendor needs it only to let this machine ask
// whether the sign-in finished.
func requestOAuthInit(ctx context.Context, secret, provider string) (oauthInit, error) {
	endpoint := zcodeBaseURL + "/api/v1/oauth/cli/init"
	// The provider is the vendor's own name of the account family.
	body, err := json.Marshal(struct {
		Provider string `json:"provider"`
	}{Provider: provider})
	if err != nil {
		return oauthInit{}, err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+secret)
	header.Set("Content-Type", "application/json")
	status, payload, err := doZCode(ctx, oauthTimeout, zcodeRequest{
		method:         http.MethodPost,
		url:            endpoint,
		header:         header,
		body:           body,
		credentialHost: hostOf(zcodeBaseURL),
		limit:          oauthBodyLimit,
	})
	if err != nil {
		return oauthInit{}, err
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return oauthInit{}, fmt.Errorf("%w: the sign-in could not start", ErrVendorTransient)
		}
		return oauthInit{}, fmt.Errorf("%w: the sign-in could not start", ErrLoginRejected)
	}
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return oauthInit{}, err
	}
	if !code.present {
		return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no business code", ErrMalformedResponse)
	}
	if !code.acceptable || code.value != 0 {
		return oauthInit{}, fmt.Errorf("%w: the sign-in was refused (code %d)", ErrLoginRejected, code.value)
	}
	fields, err := decodeFields(envelope.Data)
	if err != nil {
		return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no data", ErrMalformedResponse)
	}
	flowID, _ := stringField(fields, "flow_id", "flowId")
	if flowID == "" {
		return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no flow id", ErrMalformedResponse)
	}
	authorizeURL, _ := stringField(fields, "authorize_url", "authorizeUrl")
	if !isHTTPSURL(authorizeURL) {
		return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no HTTPS address", ErrMalformedResponse)
	}
	expiresAt, hasExpiry := timeField(fields, "expires_at", "expiresAt")
	serverTime, hasServerTime := timeField(fields, "server_time", "serverTime")
	if !hasExpiry {
		return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no expiry", ErrMalformedResponse)
	}
	pollSeconds := 0
	if raw, ok := firstField(fields, "poll_interval_sec", "pollIntervalSec"); ok {
		if err := json.Unmarshal(raw, &pollSeconds); err != nil || pollSeconds < 1 {
			return oauthInit{}, fmt.Errorf("%w: the sign-in answer carried no usable poll interval", ErrMalformedResponse)
		}
	}
	interval := time.Duration(pollSeconds) * time.Second
	if pollSeconds == 0 {
		interval = oauthPollInterval
	}
	// The lifetime is measured on the vendor's own clock: the vendor states
	// when it expires and what time it thinks it is, and the difference is
	// the truth even when this machine's clock is off.
	lifetime := expiresAt.Sub(time.Now().UTC())
	if hasServerTime {
		lifetime = expiresAt.Sub(serverTime)
	}
	if lifetime <= 0 {
		return oauthInit{}, fmt.Errorf("%w: the sign-in had already expired", ErrLoginRejected)
	}
	return oauthInit{
		flowID:       flowID,
		authorizeURL: authorizeURL,
		lifetime:     lifetime,
		pollInterval: interval,
	}, nil
}

// oauthPollResult is one poll's answer.
type oauthPollResult struct {
	status          string
	token           string
	user            zcodeUser
	businessToken   string
	businessRefresh string
}

// credentials turns a ready poll into the record to store.
//
// The token and the account are checked before anything else: a family that
// spends no business token stores the session token alone, and one that does
// must have been handed it.
func (r oauthPollResult) credentials(now time.Time, account zcodeAccount) (zcodeCredential, error) {
	if r.token == "" {
		return zcodeCredential{}, fmt.Errorf("%w: the sign-in answer carried no token", ErrMalformedResponse)
	}
	if r.user.UserID == "" {
		return zcodeCredential{}, fmt.Errorf("%w: the sign-in answer carried no account", ErrMalformedResponse)
	}
	creds := zcodeCredential{
		Version:   credentialVersion,
		JWT:       r.token,
		User:      r.user,
		UpdatedAt: now,
	}
	if !account.keepsBusinessToken() {
		// The Start Plan spends the session token alone.
		return creds, nil
	}
	if r.businessToken == "" {
		return zcodeCredential{}, fmt.Errorf("%w: the sign-in answer carried no business token", ErrMalformedResponse)
	}
	creds.BusinessToken = r.businessToken
	creds.BusinessRefreshToken = r.businessRefresh
	return creds, nil
}

// oauthPoll asks the vendor whether the sign-in finished.
//
// A transport failure or a busy vendor answers a transient error the caller
// retries; every other answer is definitive and fails at once.
func oauthPoll(ctx context.Context, secret, flowID string, account zcodeAccount) (oauthPollResult, int, error) {
	endpoint := zcodeBaseURL + "/api/v1/oauth/cli/poll/" + flowID
	header := http.Header{}
	header.Set("Authorization", "Bearer "+secret)
	status, payload, err := doZCode(ctx, oauthTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            endpoint,
		header:         header,
		credentialHost: hostOf(zcodeBaseURL),
		limit:          oauthBodyLimit,
	})
	if err != nil {
		return oauthPollResult{}, status, err
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in poll was busy", ErrVendorTransient)
		}
		return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in poll was refused", ErrLoginRejected)
	}
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return oauthPollResult{}, status, err
	}
	if !code.present {
		return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in answer carried no business code", ErrMalformedResponse)
	}
	if !code.acceptable || code.value != 0 {
		// 3004 is the vendor's authentication timeout: the flow is over.
		return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in was refused (code %d)", ErrLoginRejected, code.value)
	}
	fields, err := decodeFields(envelope.Data)
	if err != nil {
		return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in answer carried no data", ErrMalformedResponse)
	}
	rawStatus, _ := stringField(fields, "status")
	result := oauthPollResult{status: rawStatus}
	token, _ := stringField(fields, "token")
	result.token = token
	if raw, ok := firstField(fields, "user"); ok {
		userFields, err := decodeFields(raw)
		if err != nil {
			return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in answer carried no account", ErrMalformedResponse)
		}
		userID, _ := stringField(userFields, "user_id", "userId")
		name, _ := stringField(userFields, "name", "nickname")
		result.user = zcodeUser{UserID: userID, Name: name}
	}
	if account.keepsBusinessToken() {
		if raw, ok := firstField(fields, account.oauthProvider); ok {
			tokenFields, err := decodeFields(raw)
			if err != nil {
				return oauthPollResult{}, status, fmt.Errorf("%w: the sign-in answer carried no business token", ErrMalformedResponse)
			}
			access, _ := stringField(tokenFields, "access_token", "accessToken")
			refresh, _ := stringField(tokenFields, "refresh_token", "refreshToken")
			result.businessToken = access
			result.businessRefresh = refresh
		}
	}
	return result, status, nil
}

// --- the project access token ------------------------------------------------

// CredentialOptions are the choices a caller makes about the credential it
// wants.
type CredentialOptions struct {
	// Force asks for a new project access token even when the stored one
	// is still good.
	Force bool
	// RejectedFingerprint is the fingerprint of the token the caller had
	// refused. A refresh that finds the stored token already replaced
	// adopts the replacement instead of minting another one.
	RejectedFingerprint string
}

// EnsureFreshCredentials answers the stored sign-in with a project access
// token that is good for at least one more call.
//
// The token is minted under the shared per-path credential lock and the
// record is re-read inside it, so two concurrent turns mint one token
// between them: a token the vendor spends on use cannot be spent twice.
func EnsureFreshCredentials(ctx context.Context, env subscription.Env, opts CredentialOptions) (zcodeCredential, error) {
	creds, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return zcodeCredential{}, err
	}
	if !ok {
		return zcodeCredential{}, ErrNoLogin
	}
	if opts.Force {
		return forcePAT(ctx, env, creds, opts.RejectedFingerprint)
	}
	if patFresh(creds, time.Now()) {
		return creds, nil
	}
	fresh, err := refreshPAT(ctx, env, creds)
	if err != nil {
		return zcodeCredential{}, err
	}
	return fresh, nil
}

// forcePAT mints a new project access token because the one the caller holds
// was refused.
//
// It waits for the credential lock and re-reads the record inside it: another
// request may already have replaced the refused token, and adopting that
// replacement is the answer — minting a second one would spend the account's
// allowance twice.
func forcePAT(ctx context.Context, env subscription.Env, creds zcodeCredential, rejected string) (zcodeCredential, error) {
	mutex := llm.CredentialMutex(credentialPath(env.Home))
	mutex.Lock()
	defer mutex.Unlock()

	current, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return zcodeCredential{}, err
	}
	if !ok {
		return zcodeCredential{}, ErrNoLogin
	}
	if rejected != "" && current.PATFingerprint != rejected {
		// The refused token is gone: somebody replaced it while this call
		// waited for the lock.
		if patUsable(current, time.Now()) {
			return current, nil
		}
	}
	fresh, err := mintPAT(ctx, env, current)
	if err != nil {
		return zcodeCredential{}, err
	}
	return fresh, nil
}

// refreshPAT mints a project access token for a record whose token is stale.
//
// Two layers sit here. The minting itself makes two immediate attempts on a
// transient failure. A transient failure of the whole refresh may still
// leave the stored token good, so the second layer waits and tries again
// before giving up on a sign-in that still works.
func refreshPAT(ctx context.Context, env subscription.Env, creds zcodeCredential) (zcodeCredential, error) {
	mutex := llm.CredentialMutex(credentialPath(env.Home))
	mutex.Lock()
	defer mutex.Unlock()

	current, ok, err := loadCredentials(ctx, env.DB, env.Home)
	if err != nil {
		return zcodeCredential{}, err
	}
	if !ok {
		return zcodeCredential{}, ErrNoLogin
	}
	if patFresh(current, time.Now()) {
		return current, nil
	}
	fresh, err := mintPAT(ctx, env, current)
	if err == nil {
		return fresh, nil
	}
	if !errors.Is(err, ErrVendorTransient) || !patUsable(current, time.Now()) {
		return zcodeCredential{}, err
	}
	// The stored token has not expired yet: the vendor is having a bad
	// minute, not the sign-in being wrong. Wait, then try once more.
	if err := sleepContext(ctx, patRetryDelay); err != nil {
		return zcodeCredential{}, err
	}
	fresh, err = mintPAT(ctx, env, current)
	if err != nil {
		if errors.Is(err, ErrVendorTransient) && patUsable(current, time.Now()) {
			// Still good: the caller can go on with the token it has.
			return current, nil
		}
		return zcodeCredential{}, err
	}
	return fresh, nil
}

// mintPAT derives a new project access token and stores it.
//
// The lock is already held by the caller.
func mintPAT(ctx context.Context, env subscription.Env, creds zcodeCredential) (zcodeCredential, error) {
	// The expiry is measured from the moment the issuance starts, not from
	// the moment the answer arrives.
	started := time.Now().UTC()
	org, project, err := resolveAccount(ctx, creds)
	if err != nil {
		return zcodeCredential{}, err
	}
	keyID, err := ensureAPIKey(ctx, creds, org, project)
	if err != nil {
		return zcodeCredential{}, err
	}
	token, lifetime, err := requestAccessToken(ctx, creds, org, project, keyID)
	if err != nil {
		return zcodeCredential{}, err
	}
	fresh := creds
	fresh.Org = org
	fresh.Project = project
	fresh.APIKeyID = keyID
	fresh.PAT = token
	fresh.PATExpiresAt = started.Add(lifetime)
	fresh.PATFingerprint = fingerprint(token)
	fresh.UpdatedAt = time.Now().UTC()
	stored, err := storeCredentials(ctx, env.DB, env.Home, fresh)
	if err != nil {
		return zcodeCredential{}, err
	}
	if !stored {
		// A newer sign-in landed while this one was talking to the vendor:
		// that one wins, and this result is dropped.
		current, ok, err := loadCredentials(ctx, env.DB, env.Home)
		if err != nil {
			return zcodeCredential{}, err
		}
		if ok {
			return current, nil
		}
	}
	return fresh, nil
}

// patFresh reports whether a project access token is good for another call.
//
// The token is refreshed early: the vendor's own rule is "expiresAt minus two
// minutes, minus a random 0..60 seconds", so two callers that refresh at the
// same moment do not race for the last call.
func patFresh(creds zcodeCredential, now time.Time) bool {
	if creds.PAT == "" || creds.PATExpiresAt.IsZero() {
		return false
	}
	jitter := time.Duration(rand.Int63n(int64(patRefreshJitter)))
	return now.Before(creds.PATExpiresAt.Add(-patRefreshMargin).Add(-jitter))
}

// patUsable reports whether a project access token has not expired yet.
func patUsable(creds zcodeCredential, now time.Time) bool {
	if creds.PAT == "" || creds.PATExpiresAt.IsZero() {
		return false
	}
	return now.Before(creds.PATExpiresAt)
}

// resolveAccount answers the organization and project the account's own
// default ones.
//
// The personal path is the one ZCode takes: a project whose projectType is
// "2" belongs to a team and is not the personal default, and the names the
// account gives its own default organization and project win over the first
// one that turns up.
func resolveAccount(ctx context.Context, creds zcodeCredential) (string, string, error) {
	endpoint := bigModelBaseURL + "/api/biz/customer/getCustomerInfo"
	header := http.Header{}
	// This call is a personal-account call: the business token goes in raw,
	// without a Bearer prefix.
	header.Set("Authorization", creds.BusinessToken)
	status, payload, err := doZCode(ctx, bigModelTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            endpoint,
		header:         header,
		credentialHost: hostOf(bigModelBaseURL),
		limit:          patBodyLimit,
	})
	if err != nil {
		return "", "", err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", "", fmt.Errorf("%w: the business token was refused", ErrNoLogin)
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return "", "", fmt.Errorf("%w: the account lookup failed", ErrVendorTransient)
		}
		return "", "", fmt.Errorf("%w: the account lookup failed", ErrLoginRejected)
	}
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return "", "", err
	}
	if !code.present || !code.acceptable || !bigModelSuccess(code.value) {
		return "", "", fmt.Errorf("%w: the account lookup was refused", ErrLoginRejected)
	}
	fields, err := decodeFields(envelope.Data)
	if err != nil {
		return "", "", fmt.Errorf("%w: the account answer carried no data", ErrMalformedResponse)
	}
	rawOrgs, ok := firstField(fields, "organizations", "orgs")
	if !ok {
		return "", "", fmt.Errorf("%w: the account answer listed no organization", ErrMalformedResponse)
	}
	var orgs []bigModelOrganization
	if err := json.Unmarshal(rawOrgs, &orgs); err != nil || len(orgs) == 0 {
		return "", "", fmt.Errorf("%w: the account answer listed no organization", ErrMalformedResponse)
	}
	org := pickOrganization(orgs)
	if org.ID == "" {
		return "", "", fmt.Errorf("%w: the account answer listed no organization", ErrMalformedResponse)
	}
	project := pickProject(org.Projects)
	if project == "" {
		return "", "", fmt.Errorf("%w: the account answer listed no project", ErrMalformedResponse)
	}
	return org.ID, project, nil
}

// bigModelOrganization is one organization of the account.
//
// The vendor names the fields organizationId and organizationName; the short
// spellings are accepted as well, so an answer in either shape is read the
// same way. The live BigModel account answers with the long ones — an answer
// read as "id" and "name" only would leave every organization nameless, and
// the account read would refuse a login that stands (plan 493, the live
// acceptance).
type bigModelOrganization struct {
	ID       string
	Name     string
	Projects []bigModelProject
}

// UnmarshalJSON reads one organization, whichever spelling the answer used.
func (o *bigModelOrganization) UnmarshalJSON(raw []byte) error {
	var wire struct {
		OrganizationID   string            `json:"organizationId"`
		ID               string            `json:"id"`
		OrganizationName string            `json:"organizationName"`
		Name             string            `json:"name"`
		Projects         []bigModelProject `json:"projects"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	o.ID = wire.OrganizationID
	if o.ID == "" {
		o.ID = wire.ID
	}
	o.Name = wire.OrganizationName
	if o.Name == "" {
		o.Name = wire.Name
	}
	o.Projects = wire.Projects
	return nil
}

// bigModelProject is one project of an organization.
//
// As with the organization, the vendor names the fields projectId and
// projectName, and the short spellings are accepted as well. The type is
// stated as a number by the live answer and as a string by some listings, so
// it is read as either: "2" is a team project either way.
type bigModelProject struct {
	ID          string
	Name        string
	ProjectType string
}

// UnmarshalJSON reads one project, whichever spelling the answer used.
func (p *bigModelProject) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ProjectID   string          `json:"projectId"`
		ID          string          `json:"id"`
		ProjectName string          `json:"projectName"`
		Name        string          `json:"name"`
		ProjectType json.RawMessage `json:"projectType"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	p.ID = wire.ProjectID
	if p.ID == "" {
		p.ID = wire.ID
	}
	p.Name = wire.ProjectName
	if p.Name == "" {
		p.Name = wire.Name
	}
	p.ProjectType = projectTypeText(wire.ProjectType)
	return nil
}

// projectTypeText reads a project type the vendor wrote as a number or as a
// string: the live BigModel account states a number, and a listing that writes
// it as a string means the same thing.
func projectTypeText(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return ""
	}
	return strings.Trim(text, `"`)
}

// pickOrganization answers the account's default organization: the one whose
// name says so, otherwise the first one.
func pickOrganization(orgs []bigModelOrganization) bigModelOrganization {
	for _, org := range orgs {
		if strings.Contains(org.Name, "默认机构") {
			return org
		}
	}
	return orgs[0]
}

// pickProject answers the account's default project: the one whose name says
// so, otherwise the first one that is not a team project.
func pickProject(projects []bigModelProject) string {
	var first string
	for _, project := range projects {
		if project.ProjectType == "2" {
			continue
		}
		if first == "" {
			first = project.ID
		}
		if strings.Contains(project.Name, "默认项目") {
			return project.ID
		}
	}
	return first
}

// bigModelKey is one project API key.
//
// The vendor names the key's own id apiKey; the short spelling is accepted as
// well.
type bigModelKey struct {
	ID   string
	Name string
}

// UnmarshalJSON reads one key, whichever spelling the answer used.
func (k *bigModelKey) UnmarshalJSON(raw []byte) error {
	var wire struct {
		APIKey string `json:"apiKey"`
		ID     string `json:"id"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	k.ID = wire.APIKey
	if k.ID == "" {
		k.ID = wire.ID
	}
	k.Name = wire.Name
	return nil
}

// ensureAPIKey answers the project API key the sign-in uses, and creates it
// when the project holds none.
//
// Creating it is part of what the user approved by signing in, so it happens
// without a second question — but the key is created under the name the
// vendor's own client uses, never under one this build invents.
func ensureAPIKey(ctx context.Context, creds zcodeCredential, org, project string) (string, error) {
	listEndpoint := fmt.Sprintf("%s/api/biz/v1/organization/%s/projects/%s/api_keys", bigModelBaseURL, org, project)
	header := http.Header{}
	header.Set("Authorization", "Bearer "+creds.BusinessToken)
	status, payload, err := doZCode(ctx, bigModelTimeout, zcodeRequest{
		method:         http.MethodGet,
		url:            listEndpoint,
		header:         header,
		credentialHost: hostOf(bigModelBaseURL),
		limit:          patBodyLimit,
	})
	if err != nil {
		return "", err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", fmt.Errorf("%w: the business token was refused", ErrNoLogin)
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return "", fmt.Errorf("%w: the key lookup failed", ErrVendorTransient)
		}
		return "", fmt.Errorf("%w: the key lookup failed", ErrLoginRejected)
	}
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return "", err
	}
	if !code.present || !code.acceptable || !bigModelSuccess(code.value) {
		return "", fmt.Errorf("%w: the key lookup was refused", ErrLoginRejected)
	}
	keys, err := readKeyRows(envelope.Data)
	if err == nil {
		for _, key := range keys {
			if key.Name == apiKeyName && key.ID != "" {
				return key.ID, nil
			}
		}
	}
	return createAPIKey(ctx, creds, org, project)
}

// readKeyRows reads the key list a project holds.
//
// The live answer carries the rows as the envelope's own data — an array of
// rows — and a listing that carries them under api_keys is read as that too.
// The row's id is the apiKey field, which is what the vendor calls the key.
func readKeyRows(raw json.RawMessage) ([]bigModelKey, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("%w: the key answer carried no data", ErrMalformedResponse)
	}
	if strings.HasPrefix(trimmed, "[") {
		var rows []bigModelKey
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		return rows, nil
	}
	fields, err := decodeFields(raw)
	if err != nil {
		return nil, err
	}
	rawKeys, ok := firstField(fields, "api_keys", "apiKeys", "keys")
	if !ok {
		return nil, fmt.Errorf("%w: the key answer listed no key", ErrMalformedResponse)
	}
	var rows []bigModelKey
	if err := json.Unmarshal(rawKeys, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// createAPIKey mints the project API key the sign-in uses.
func createAPIKey(ctx context.Context, creds zcodeCredential, org, project string) (string, error) {
	endpoint := fmt.Sprintf("%s/api/biz/v1/organization/%s/projects/%s/api_keys", bigModelBaseURL, org, project)
	body, err := json.Marshal(map[string]any{"name": apiKeyName, "usageScene": 1})
	if err != nil {
		return "", err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+creds.BusinessToken)
	header.Set("Content-Type", "application/json")
	status, payload, err := doZCode(ctx, bigModelTimeout, zcodeRequest{
		method:         http.MethodPost,
		url:            endpoint,
		header:         header,
		body:           body,
		credentialHost: hostOf(bigModelBaseURL),
		limit:          patBodyLimit,
	})
	if err != nil {
		return "", err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", fmt.Errorf("%w: the business token was refused", ErrNoLogin)
	}
	if status != http.StatusOK {
		if retryableStatus(status) {
			return "", fmt.Errorf("%w: the key could not be created", ErrVendorTransient)
		}
		return "", fmt.Errorf("%w: the key could not be created", ErrLoginRejected)
	}
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return "", err
	}
	if !code.present || !code.acceptable || !bigModelSuccess(code.value) {
		return "", fmt.Errorf("%w: the key could not be created", ErrLoginRejected)
	}
	fields, err := decodeFields(envelope.Data)
	if err != nil {
		return "", fmt.Errorf("%w: the created key carried no data", ErrMalformedResponse)
	}
	keyID, _ := stringField(fields, "id", "api_key_id", "apiKeyId")
	if keyID == "" {
		return "", fmt.Errorf("%w: the created key carried no id", ErrMalformedResponse)
	}
	return keyID, nil
}

// requestAccessToken mints a project access token.
//
// The endpoint is the only one that takes the business token as a Bearer
// credential; the customer and key endpoints above take it raw.
func requestAccessToken(ctx context.Context, creds zcodeCredential, org, project, keyID string) (string, time.Duration, error) {
	endpoint := fmt.Sprintf("%s/api/biz/v1/organization/%s/projects/%s/api_keys/%s/access_tokens",
		bigModelBaseURL, org, project, keyID)
	body, err := json.Marshal(map[string]any{"clientType": clientType, "clientVersion": protocolVersion})
	if err != nil {
		return "", 0, err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+creds.BusinessToken)
	header.Set("Content-Type", "application/json")

	// Two immediate attempts: the token is minted on the account's behalf,
	// and a busy vendor should not cost the user their sign-in.
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		status, payload, err := doZCode(ctx, bigModelTimeout, zcodeRequest{
			method:         http.MethodPost,
			url:            endpoint,
			header:         header,
			body:           body,
			credentialHost: hostOf(bigModelBaseURL),
			limit:          patBodyLimit,
		})
		if err != nil {
			lastErr = err
			if attempt == 0 && sleepContext(ctx, patRetryBackoff(attempt)) == nil {
				continue
			}
			return "", 0, lastErr
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			// The business token is refused: this ZCode version carries no
			// exchange implementation, so the answer is a new sign-in.
			return "", 0, fmt.Errorf("%w: the business token was refused", ErrNoLogin)
		}
		if status != http.StatusOK {
			if retryableStatus(status) {
				lastErr = fmt.Errorf("%w: the access token could not be minted", ErrVendorTransient)
				if attempt == 0 {
					if err := sleepContext(ctx, patRetryBackoff(attempt)); err != nil {
						return "", 0, err
					}
					continue
				}
				return "", 0, lastErr
			}
			return "", 0, fmt.Errorf("%w: the access token could not be minted", ErrLoginRejected)
		}
		token, lifetime, err := parseAccessToken(payload)
		if err != nil {
			return "", 0, err
		}
		return token, lifetime, nil
	}
	return "", 0, lastErr
}

// patRetryBackoff is the pause before the second issuance attempt: 250 to
// 1000 milliseconds, so two attempts do not arrive together.
func patRetryBackoff(attempt int) time.Duration {
	base := 250 * time.Millisecond
	if attempt > 0 {
		base = 500 * time.Millisecond
	}
	jitter := time.Duration(rand.Int63n(int64(750 * time.Millisecond)))
	return base + jitter
}

// parseAccessToken reads the access token answer.
//
// A missing enable means enabled; an explicit enable of false is refused —
// the vendor minted nothing worth using. The lifetime is what the vendor
// states; the cache expiry is computed from it by the caller.
func parseAccessToken(payload []byte) (string, time.Duration, error) {
	envelope, code, err := readEnvelope(payload, true)
	if err != nil {
		return "", 0, err
	}
	if !code.present || !code.acceptable || !bigModelSuccess(code.value) {
		return "", 0, fmt.Errorf("%w: the access token was refused", ErrLoginRejected)
	}
	fields, err := decodeFields(envelope.Data)
	if err != nil {
		return "", 0, fmt.Errorf("%w: the access token answer carried no data", ErrMalformedResponse)
	}
	enabled := true
	if raw, ok := firstField(fields, "enable"); ok {
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", 0, fmt.Errorf("%w: the access token answer carried no usable enable flag", ErrMalformedResponse)
		}
		enabled = value
	}
	if !enabled {
		return "", 0, fmt.Errorf("%w: the access token is disabled", ErrLoginRejected)
	}
	token, _ := stringField(fields, "access_token", "accessToken")
	if token == "" {
		return "", 0, fmt.Errorf("%w: the access token answer carried no token", ErrMalformedResponse)
	}
	var expiresIn int64
	if raw, ok := firstField(fields, "expires_in", "expiresIn"); ok {
		if err := json.Unmarshal(raw, &expiresIn); err != nil {
			return "", 0, fmt.Errorf("%w: the access token answer carried no usable lifetime", ErrMalformedResponse)
		}
	}
	if expiresIn <= 0 {
		return "", 0, fmt.Errorf("%w: the access token answer carried no usable lifetime", ErrMalformedResponse)
	}
	expiresAt, hasExpiry := timeField(fields, "expires_at", "expiresAt")
	if !hasExpiry || expiresAt.IsZero() {
		return "", 0, fmt.Errorf("%w: the access token answer carried no expiry", ErrMalformedResponse)
	}
	return token, time.Duration(expiresIn) * time.Second, nil
}

// bigModelSuccess reports whether a BigModel business code is a success. The
// biz endpoints spell success as 0 or as 200, in numbers or in strings.
func bigModelSuccess(code int) bool {
	return code == 0 || code == 200
}

// sleepContext waits for the given duration, or until the context ends. It
// answers the context's error when it ended early.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// --- small readers -----------------------------------------------------------

// decodeFields reads a JSON object into its raw fields.
func decodeFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: the answer carried nothing", ErrMalformedResponse)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("%w: the answer is not an object", ErrMalformedResponse)
	}
	return fields, nil
}

// firstField answers the first of the named fields that is there.
func firstField(fields map[string]json.RawMessage, names ...string) (json.RawMessage, bool) {
	for _, name := range names {
		if raw, ok := fields[name]; ok {
			return raw, true
		}
	}
	return nil, false
}

// stringField reads a string field, accepting the spellings the vendor uses.
func stringField(fields map[string]json.RawMessage, names ...string) (string, bool) {
	raw, ok := firstField(fields, names...)
	if !ok {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return strings.TrimSpace(value), true
}

// timeField reads a timestamp field.
//
// The vendor writes seconds and milliseconds in the same field; a value past
// the year 5138 read as seconds is a millisecond value, and there is no other
// way to tell them apart.
func timeField(fields map[string]json.RawMessage, names ...string) (time.Time, bool) {
	raw, ok := firstField(fields, names...)
	if !ok {
		return time.Time{}, false
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return time.Time{}, false
	}
	value, err := number.Int64()
	if err != nil {
		return time.Time{}, false
	}
	return unixTime(value), true
}

// unixTime reads a Unix timestamp in seconds or milliseconds.
func unixTime(value int64) time.Time {
	const millisecondThreshold = 100_000_000_000
	if value >= millisecondThreshold {
		return time.UnixMilli(value).UTC()
	}
	return time.Unix(value, 0).UTC()
}

// hostOf answers the host of a base URL, which is the host a credential of
// that origin may be sent to.
func hostOf(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

// isHTTPSURL reports whether an address is one this build may open: HTTPS,
// and no userinfo in it.
func isHTTPSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	if parsed.User != nil {
		return false
	}
	return parsed.Host != ""
}

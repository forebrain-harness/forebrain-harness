// auth_test.go drives every network path of the sign-in against httptest
// servers with temp-dir homes: no real ZCode or BigModel endpoint is
// contacted, and no real token is read or written. Every credential in here
// is synthetic.
package zcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// testState opens a throwaway state database the sign-in can live in.
func testState(t *testing.T) *sql.DB {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// saveKnobs restores every package-level knob a test may move, so a test that
// shortens a deadline cannot leave another test reading it.
func saveKnobs(t *testing.T) {
	t.Helper()
	baseZ, baseB := zcodeBaseURL, bigModelBaseURL
	timeout, interval := oauthTimeout, oauthPollInterval
	bigTimeout, retryDelay := bigModelTimeout, patRetryDelay
	margin, jitter := patRefreshMargin, patRefreshJitter
	client := zcodeHTTPClient
	t.Cleanup(func() {
		zcodeBaseURL, bigModelBaseURL = baseZ, baseB
		oauthTimeout, oauthPollInterval = timeout, interval
		bigModelTimeout, patRetryDelay = bigTimeout, retryDelay
		patRefreshMargin, patRefreshJitter = margin, jitter
		zcodeHTTPClient = client
		// The release cache is package state: a test that filled it must
		// not hand its document to the next test.
		releaseCache.Lock()
		releaseCache.documents = map[string]zcodeProviderDocument{}
		releaseCache.Unlock()
	})
}

// withServer points both origins at one test server for the length of a test.
func withServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	saveKnobs(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	zcodeBaseURL = server.URL
	bigModelBaseURL = server.URL
	return server
}

// writeJSON answers with one JSON body.
func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

// storeCredential writes one sign-in the way the plugin does.
func storeCredential(t *testing.T, db *sql.DB, home string, creds zcodeCredential) {
	t.Helper()
	if err := bigModelStore.save(context.Background(), db, home, creds); err != nil {
		t.Fatalf("save credential: %v", err)
	}
}

// signedIn is a usable sign-in: a business token, a ZCode token and an
// account.
func signedIn(home string) zcodeCredential {
	return zcodeCredential{
		Version:       credentialVersion,
		JWT:           "zcode-jwt",
		BusinessToken: "business-token",
		User:          zcodeUser{UserID: "user-1", Name: "Tester"},
		UpdatedAt:     time.Now().UTC(),
	}
}

// --- the bounded primitives --------------------------------------------------

func TestZCodePollSecretIsRandomLowercaseHex(t *testing.T) {
	first, err := newPollSecret()
	if err != nil {
		t.Fatalf("poll secret: %v", err)
	}
	second, err := newPollSecret()
	if err != nil {
		t.Fatalf("poll secret: %v", err)
	}
	for _, secret := range []string{first, second} {
		if len(secret) != 64 {
			t.Fatalf("poll secret is %d characters, want 64", len(secret))
		}
		for _, r := range secret {
			if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
				t.Fatalf("poll secret %q holds a character outside lowercase hex", secret)
			}
		}
	}
	if first == second {
		t.Fatal("two poll secrets are the same; the secret is not random")
	}
}

func TestZCodeEnvelopeCodeReadsNumbersAndStrings(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		allowString    bool
		wantCode       int
		wantPresent    bool
		wantAcceptable bool
	}{
		{name: "zero", body: `{"code":0}`, wantCode: 0, wantPresent: true, wantAcceptable: true},
		{name: "two hundred", body: `{"code":200}`, wantCode: 200, wantPresent: true, wantAcceptable: true},
		{name: "missing", body: `{}`},
		{name: "null", body: `{"code":null}`},
		{name: "string zero", body: `{"code":"0"}`, allowString: true, wantCode: 0, wantPresent: true, wantAcceptable: true},
		{name: "string zero refused", body: `{"code":"0"}`, wantPresent: true},
		{name: "not a number", body: `{"code":"zero"}`, allowString: true, wantPresent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, code, err := readEnvelope([]byte(tc.body), tc.allowString)
			if err != nil {
				t.Fatalf("read envelope: %v", err)
			}
			if code.present != tc.wantPresent {
				t.Fatalf("present = %v, want %v", code.present, tc.wantPresent)
			}
			if code.acceptable != tc.wantAcceptable {
				t.Fatalf("acceptable = %v, want %v", code.acceptable, tc.wantAcceptable)
			}
			if code.value != tc.wantCode {
				t.Fatalf("code = %d, want %d", code.value, tc.wantCode)
			}
		})
	}
}

func TestBoundedBodyCapRefusesAnOversizedAnswer(t *testing.T) {
	oversized := strings.Repeat("x", int(oauthBodyLimit)+16)
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(oversized))
	}))
	_, _, err := doZCode(context.Background(), 5*time.Second, zcodeRequest{
		method: http.MethodGet,
		url:    zcodeBaseURL + "/probe",
		limit:  oauthBodyLimit,
	})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("oversized answer: %v, want a malformed answer", err)
	}
}

func TestBoundedAnswerRejectsAMalformedBody(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("this is not an envelope"))
	}))
	_, payload, err := doZCode(context.Background(), 5*time.Second, zcodeRequest{
		method: http.MethodGet,
		url:    zcodeBaseURL + "/probe",
		limit:  oauthBodyLimit,
	})
	if err != nil {
		t.Fatalf("read answer: %v", err)
	}
	if _, _, err := readEnvelope(payload, true); !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("malformed answer: %v, want a malformed answer", err)
	}
}

func TestBoundedCallRefusesANonHTTPSOrigin(t *testing.T) {
	_, _, err := doZCode(context.Background(), 5*time.Second, zcodeRequest{
		method: http.MethodGet,
		url:    "http://bigmodel.cn/api/monitor/usage/quota/limit",
		limit:  quotaBodyLimit,
	})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("plaintext origin: %v, want a malformed answer", err)
	}
}

func TestBoundedCallRefusesACredentialOnAnotherHost(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":0}`)
	}))
	_, _, err := doZCode(context.Background(), 5*time.Second, zcodeRequest{
		method:         http.MethodGet,
		url:            zcodeBaseURL + "/probe",
		credentialHost: "bigmodel.cn",
		limit:          oauthBodyLimit,
	})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("foreign origin: %v, want a malformed answer", err)
	}
}

func TestBoundedCallAnswersATimeoutAsTransient(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, `{"code":0}`)
	}))
	start := time.Now()
	_, _, err := doZCode(context.Background(), 20*time.Millisecond, zcodeRequest{
		method: http.MethodGet,
		url:    zcodeBaseURL + "/probe",
		limit:  oauthBodyLimit,
	})
	if !errors.Is(err, ErrVendorTransient) {
		t.Fatalf("timed out call: %v, want a transient failure", err)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("the call took %s; the timeout did not bound it", elapsed)
	}
}

func TestBoundedCallAnswersACancellation(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, `{"code":0}`)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, _, err := doZCode(ctx, 5*time.Second, zcodeRequest{
		method: http.MethodGet,
		url:    zcodeBaseURL + "/probe",
		limit:  oauthBodyLimit,
	})
	if !errors.Is(err, ErrVendorTransient) {
		t.Fatalf("cancelled call: %v, want a transient failure", err)
	}
}

// --- the CLI sign-in ---------------------------------------------------------

// oauthMock is the OAuth side of a test server.
type oauthMock struct {
	mu sync.Mutex
	// initBody is what the init endpoint answers.
	initBody string
	// pollBodies are what the poll endpoint answers, in order; the last one
	// repeats.
	pollBodies []string
	polls      int
	initCalls  int
	// pollStatus is the status the poll endpoint answers with, when set.
	pollStatus int
}

func (m *oauthMock) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/oauth/cli/init", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.initCalls++
		body := m.initBody
		m.mu.Unlock()
		writeJSON(w, body)
	})
	mux.HandleFunc("/api/v1/oauth/cli/poll/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		index := m.polls
		m.polls++
		var body string
		if index < len(m.pollBodies) {
			body = m.pollBodies[index]
		} else if len(m.pollBodies) > 0 {
			body = m.pollBodies[len(m.pollBodies)-1]
		}
		status := m.pollStatus
		m.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
		}
		writeJSON(w, body)
	})
	return mux
}

// initAnswer is a sign-in flow the vendor accepts.
func initAnswer(now time.Time, lifetime time.Duration) string {
	return fmt.Sprintf(`{"code":0,"data":{"flow_id":"flow-1","authorize_url":"https://bigmodel.cn/oauth/cli/authorize?flow=flow-1","expires_at":%d,"poll_interval_sec":1,"server_time":%d}}`,
		now.Add(lifetime).Unix(), now.Unix())
}

func TestOAuthLoginPollsUntilTheSignInIsReady(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody: initAnswer(now, 5*time.Minute),
		pollBodies: []string{
			`{"code":0,"data":{"status":"pending"}}`,
			`{"code":0,"data":{"status":"ready","token":"zcode-jwt","user":{"user_id":"user-1","name":"Tester"},"bigmodel":{"access_token":"business-token","refresh_token":"business-refresh"}}}`,
		},
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()

	login, err := NewLogin(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	if login.AuthorizeURL() != "https://bigmodel.cn/oauth/cli/authorize?flow=flow-1" {
		t.Fatalf("authorize URL = %q", login.AuthorizeURL())
	}
	if err := login.Wait(context.Background(), subscription.Env{DB: db, Home: home}); err != nil {
		t.Fatalf("wait: %v", err)
	}
	creds, ok, err := loadCredentials(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load credentials: %v (found %v)", err, ok)
	}
	if creds.JWT != "zcode-jwt" || creds.BusinessToken != "business-token" {
		t.Fatalf("stored credential = %+v; the sign-in was not stored", creds)
	}
	if creds.User.UserID != "user-1" {
		t.Fatalf("stored account = %q, want user-1", creds.User.UserID)
	}
	if mock.polls != 2 {
		t.Fatalf("poll count = %d, want 2", mock.polls)
	}
}

// TestOAuthLoginReplacesADifferentAccountsRecord proves a finished sign-in
// takes the record over even when it belongs to another account: signing in as
// someone else is how a person switches accounts, and the old account's
// record — including the plan snapshot Offers filters by — must not survive it.
func TestOAuthLoginReplacesADifferentAccountsRecord(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody: initAnswer(now, 5*time.Minute),
		pollBodies: []string{
			`{"code":0,"data":{"status":"ready","token":"zcode-jwt-2","user":{"user_id":"user-2","name":"Other"},"bigmodel":{"access_token":"business-token-2","refresh_token":"business-refresh-2"}}}`,
		},
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	old := signedIn(home)
	old.StartPlan = &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: now}
	storeCredential(t, db, home, old)
	env := subscription.Env{DB: db, Home: home}

	login, err := NewLogin(context.Background(), env)
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	defer login.Cancel()
	if err := login.Wait(context.Background(), env); err != nil {
		t.Fatalf("wait: %v", err)
	}
	creds, ok, err := loadCredentials(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load credentials: %v (found %v)", err, ok)
	}
	if creds.User.UserID != "user-2" || creds.JWT != "zcode-jwt-2" || creds.BusinessToken != "business-token-2" {
		t.Fatalf("the stored record = %+v, want the new account's sign-in", creds)
	}
	if creds.StartPlan != nil {
		t.Errorf("the old account's plan snapshot survived the switch: %+v", creds.StartPlan)
	}
}

func TestOAuthLoginFailsOnABusinessRefusal(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody:   initAnswer(now, 5*time.Minute),
		pollBodies: []string{`{"code":3004,"message":"authentication timeout"}`},
	}
	withServer(t, mock.handler(t))
	login, err := NewLogin(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	err = login.Wait(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("refused sign-in: %v, want a refused sign-in", err)
	}
}

func TestOAuthLoginFailsOnAMissingReadyField(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody: initAnswer(now, 5*time.Minute),
		pollBodies: []string{
			`{"code":0,"data":{"status":"ready","token":"zcode-jwt","bigmodel":{"access_token":"business-token"}}}`,
		},
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	login, err := NewLogin(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	err = login.Wait(context.Background(), subscription.Env{DB: db, Home: home})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("incomplete sign-in: %v, want a malformed answer", err)
	}
}

func TestOAuthLoginRefusesAnInitAnswerWithNoAddress(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":0,"data":{"flow_id":"flow-1","expires_at":4102444800,"poll_interval_sec":1}}`)
	}))
	_, err := NewLogin(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("init answer with no address: %v, want a malformed answer", err)
	}
}

func TestOAuthLoginRefusesAPlaintextAddress(t *testing.T) {
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"code":0,"data":{"flow_id":"flow-1","authorize_url":"http://bigmodel.cn/authorize","expires_at":4102444800,"poll_interval_sec":1}}`)
	}))
	_, err := NewLogin(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("init answer with a plaintext address: %v, want a malformed answer", err)
	}
}

func TestOAuthLoginRetriesABusyVendorAndGivesUpOnARefusal(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody:   initAnswer(now, 5*time.Minute),
		pollBodies: []string{`{"code":0,"data":{"status":"pending"}}`},
		pollStatus: http.StatusTooManyRequests,
	}
	withServer(t, mock.handler(t))
	login, err := NewLogin(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	// The vendor's own poll interval is a second, so the retry needs a
	// deadline that outlives one wait.
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	err = login.Wait(ctx, subscription.Env{DB: testState(t), Home: t.TempDir()})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("busy vendor: %v, want the caller's deadline", err)
	}
	if mock.polls < 2 {
		t.Fatalf("poll count = %d; a busy vendor was not retried", mock.polls)
	}
}

func TestOAuthLoginCancelStopsTheFlow(t *testing.T) {
	now := time.Now()
	mock := &oauthMock{
		initBody:   initAnswer(now, 5*time.Minute),
		pollBodies: []string{`{"code":0,"data":{"status":"pending"}}`},
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	login, err := NewLogin(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- login.Wait(context.Background(), subscription.Env{DB: db, Home: home})
	}()
	time.Sleep(50 * time.Millisecond)
	login.Cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the cancelled sign-in succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled sign-in kept running")
	}
}

func TestOAuthLoginIsBoundedByTheServersOwnExpiry(t *testing.T) {
	// The vendor states an expiry that is already past, measured on its own
	// clock: the flow must not run.
	withServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"flow_id":"flow-1","authorize_url":"https://bigmodel.cn/authorize","expires_at":%d,"poll_interval_sec":1,"server_time":%d}}`,
			time.Now().Add(-time.Minute).Unix(), time.Now().Unix()))
	}))
	_, err := NewLogin(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()})
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("expired flow: %v, want a refused sign-in", err)
	}
}

// --- the credential store ----------------------------------------------------

func TestCredentialFileIsWrittenPrivate(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	info, err := os.Stat(filepath.Join(home, "zcode.json"))
	if err != nil {
		t.Fatalf("stat credential file: %v", err)
	}
	// Windows has no POSIX mode bits: every file reports 0666 there.
	if mode := info.Mode().Perm(); runtime.GOOS != "windows" && mode != 0o600 {
		t.Fatalf("credential file mode = %o, want 600", mode)
	}
}

func TestCredentialTheFresherSideWins(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	older := signedIn(home)
	older.UpdatedAt = time.Now().UTC().Add(-time.Hour)
	newer := signedIn(home)
	newer.JWT = "newer-jwt"
	newer.UpdatedAt = time.Now().UTC()

	storeCredential(t, db, home, older)
	if err := os.WriteFile(filepath.Join(home, "zcode.json"), mustJSON(t, newer), 0o600); err != nil {
		t.Fatalf("write credential file: %v", err)
	}
	creds, ok, err := loadCredentials(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load credentials: %v (found %v)", err, ok)
	}
	if creds.JWT != "newer-jwt" {
		t.Fatalf("loaded JWT = %q, want the fresher side", creds.JWT)
	}

	// The other way round: the store is the fresher side.
	storeCredential(t, db, home, newer)
	if err := os.WriteFile(filepath.Join(home, "zcode.json"), mustJSON(t, older), 0o600); err != nil {
		t.Fatalf("write credential file: %v", err)
	}
	creds, ok, err = loadCredentials(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load credentials: %v (found %v)", err, ok)
	}
	if creds.JWT != "newer-jwt" {
		t.Fatalf("loaded JWT = %q, want the fresher side", creds.JWT)
	}
}

func TestCredentialAnUnreadableSideIsATypedFailure(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	if err := os.WriteFile(filepath.Join(home, "zcode.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write credential file: %v", err)
	}
	_, _, err := loadCredentials(context.Background(), db, home)
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("unreadable side: %v, want a malformed answer", err)
	}
	// The other side must survive the failure.
	raw, err := os.ReadFile(filepath.Join(home, "zcode.json"))
	if err != nil {
		t.Fatalf("read credential file: %v", err)
	}
	if string(raw) != "{not json" {
		t.Fatal("the unreadable side was overwritten instead of reported")
	}
}

func TestLogoutRemovesOnlyForebrainsOwnRecord(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	other := filepath.Join(home, "zcode-vendor-file.json")
	if err := os.WriteFile(other, []byte(`{"vendor":"zcode"}`), 0o600); err != nil {
		t.Fatalf("write vendor file: %v", err)
	}
	if err := clearCredentials(context.Background(), db, home); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, ok, _ := loadCredentials(context.Background(), db, home); ok {
		t.Fatal("the sign-in survived the logout")
	}
	if _, err := os.Stat(filepath.Join(home, "zcode.json")); !os.IsNotExist(err) {
		t.Fatal("the sign-in file survived the logout")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("the logout removed a file that is not Forebrain's own record")
	}
}

// --- the project access token ------------------------------------------------

// bigModelMock is the BigModel side of a test server.
type bigModelMock struct {
	mu sync.Mutex
	// customerBody is what the customer endpoint answers.
	customerBody string
	// keys are the project API keys the project holds.
	keys []bigModelKey
	// keyListBody is what the key list answers with, verbatim, when set: the
	// live answer carries the rows as the envelope's own data.
	keyListBody string
	// accessTokenBody is what the access token endpoint answers.
	accessTokenBody string
	// accessTokenStatus is the status the access token endpoint answers
	// with, when set.
	accessTokenStatus int
	// accessTokenFailures is how many times the access token endpoint
	// fails before it answers.
	accessTokenFailures int

	accessTokenCalls int
	keyCreateCalls   int
	keyListCalls     int
	customerCalls    int
	// authorizations records the Authorization header of every call, in
	// order.
	authorizations []string
	// accessTokenRequests records the bodies the access token endpoint was
	// asked with.
	accessTokenRequests []string
	// keyCreateRequests records the bodies the key creation was asked with.
	keyCreateRequests []string
	// quotaBody is what the allowance endpoint answers.
	quotaBody string
	// quotaStatus is the status the allowance endpoint answers with, when
	// set.
	quotaStatus int
	// quotaCalls counts the allowance reads.
	quotaCalls int
}

func (m *bigModelMock) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/biz/customer/getCustomerInfo", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.customerCalls++
		body := m.customerBody
		m.authorizations = append(m.authorizations, r.Header.Get("Authorization"))
		m.mu.Unlock()
		writeJSON(w, body)
	})
	mux.HandleFunc("/api/monitor/usage/quota/limit", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.quotaCalls++
		body := m.quotaBody
		status := m.quotaStatus
		m.authorizations = append(m.authorizations, r.Header.Get("Authorization"))
		m.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, body)
	})
	mux.HandleFunc("/api/biz/v1/organization/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.authorizations = append(m.authorizations, r.Header.Get("Authorization"))
		if strings.HasSuffix(r.URL.Path, "/api_keys") {
			if r.Method == http.MethodPost {
				m.keyCreateCalls++
				m.keyCreateRequests = append(m.keyCreateRequests, readBody(t, r))
				body := fmt.Sprintf(`{"code":0,"data":{"id":"key-new","name":"%s"}}`, apiKeyName)
				m.mu.Unlock()
				writeJSON(w, body)
				return
			}
			m.keyListCalls++
			if m.keyListBody != "" {
				body := m.keyListBody
				m.mu.Unlock()
				writeJSON(w, body)
				return
			}
			keys := make([]map[string]any, 0, len(m.keys))
			for _, key := range m.keys {
				keys = append(keys, map[string]any{"id": key.ID, "name": key.Name})
			}
			raw, err := json.Marshal(keys)
			if err != nil {
				t.Fatalf("marshal keys: %v", err)
			}
			body := fmt.Sprintf(`{"code":0,"data":{"api_keys":%s}}`, raw)
			m.mu.Unlock()
			writeJSON(w, body)
			return
		}
		m.accessTokenCalls++
		m.accessTokenRequests = append(m.accessTokenRequests, readBody(t, r))
		failures := m.accessTokenFailures
		status := m.accessTokenStatus
		body := m.accessTokenBody
		m.mu.Unlock()
		if failures > 0 {
			m.mu.Lock()
			m.accessTokenFailures--
			m.mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, body)
	})
	return mux
}

// customerAnswer is the account answer the mock gives by default.
func customerAnswer() string {
	return `{"code":0,"data":{"organizations":[{"id":"org-1","name":"默认机构","projects":[{"id":"proj-1","name":"默认项目","projectType":"1"},{"id":"proj-2","name":"团队项目","projectType":"2"}]}]}}`
}

// accessTokenAnswer is the access token answer the mock gives by default.
func accessTokenAnswer(token string, expiresIn int, expiresAt int64) string {
	return fmt.Sprintf(`{"code":0,"data":{"enable":true,"accessToken":%q,"tokenType":"Bearer","expiresIn":%d,"expiresAt":%d}}`,
		token, expiresIn, expiresAt)
}

func TestProjectTheDefaultOrganizationAndProjectAreChosen(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	storeCredential(t, db, home, creds)

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.Org != "org-1" || fresh.Project != "proj-1" {
		t.Fatalf("org/project = %q/%q, want org-1/proj-1", fresh.Org, fresh.Project)
	}
	if fresh.PAT != "pat-1" {
		t.Fatalf("access token = %q", fresh.PAT)
	}
}

// The live BigModel account names its fields organizationId/organizationName
// and projectId/projectName, not id/name, and states the project type as a
// number. An answer in that shape is read the same way, so the default
// organization and project are still chosen and a login that stands is not
// refused (plan 493, the live acceptance).
func TestTheLiveAccountFieldNamesAreRead(t *testing.T) {
	mock := &bigModelMock{
		customerBody: `{"code":0,"data":{"organizations":[{"organizationId":"org-live","organizationName":"默认机构",` +
			`"isDefault":true,"role":"owner","projects":[{"projectId":"proj-live","projectName":"默认项目",` +
			`"projectType":1,"isDefault":true,"status":"active"}]}]}}`,
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.Org != "org-live" || fresh.Project != "proj-live" {
		t.Fatalf("org/project = %q/%q, want org-live/proj-live", fresh.Org, fresh.Project)
	}
	if fresh.PAT != "pat-1" {
		t.Fatalf("access token = %q", fresh.PAT)
	}
}

// The live key list carries the rows as the envelope's own data — an array —
// and names each row's id apiKey. The key this build uses is found in that
// answer, so the sign-in reuses the account's own key instead of minting
// another one (plan 493, the live acceptance).
func TestTheLiveKeyListShapeIsRead(t *testing.T) {
	mock := &bigModelMock{
		customerBody: customerAnswer(),
		keyListBody: `{"total":2,"code":0,"data":[` +
			`{"apiKey":"key-other","name":"chat-zai-personal","keyType":1,"usageScene":-1},` +
			`{"apiKey":"key-live","name":"zcode-api-key","keyType":1,"usageScene":1}]}`,
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.APIKeyID != "key-live" {
		t.Fatalf("key = %q, want key-live: the account's own key is reused", fresh.APIKeyID)
	}
	if mock.keyCreateCalls != 0 {
		t.Fatalf("key creations = %d, want none: the account already holds the key", mock.keyCreateCalls)
	}
}

func TestProjectATeamProjectIsNotThePersonalDefault(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    `{"code":0,"data":{"organizations":[{"id":"org-1","name":"我的机构","projects":[{"id":"proj-team","name":"默认项目","projectType":"2"},{"id":"proj-own","name":"个人项目","projectType":"1"}]}]}}`,
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.Project != "proj-own" {
		t.Fatalf("project = %q, want proj-own: a team project is not the personal default", fresh.Project)
	}
}

func TestProjectAnExistingKeyIsReusedAndAMissingOneIsCreated(t *testing.T) {
	// The project holds the key already: nothing is created.
	reuse := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}, {ID: "key-2", Name: "other"}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, reuse.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.APIKeyID != "key-1" {
		t.Fatalf("key id = %q, want key-1", fresh.APIKeyID)
	}
	if reuse.keyCreateCalls != 0 {
		t.Fatalf("key creation count = %d; an existing key must not be replaced", reuse.keyCreateCalls)
	}

	// The project holds none: the key is created under the vendor's name.
	create := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-2", Name: "other"}},
		accessTokenBody: accessTokenAnswer("pat-2", 3600, 1799999999000),
	}
	withServer(t, create.handler(t))
	home2 := t.TempDir()
	storeCredential(t, db, home2, signedIn(home2))
	fresh, err = EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home2}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if create.keyCreateCalls != 1 {
		t.Fatalf("key creation count = %d, want 1", create.keyCreateCalls)
	}
	if got := create.keyCreateRequests[0]; got != `{"name":"zcode-api-key","usageScene":1}` {
		t.Fatalf("key creation body = %s", got)
	}
	if fresh.APIKeyID != "key-new" {
		t.Fatalf("key id = %q, want key-new", fresh.APIKeyID)
	}
}

func TestProjectEachEndpointCarriesItsOwnCredentialForm(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	if _, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{}); err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.authorizations) < 3 {
		t.Fatalf("recorded %d authorizations, want the three calls", len(mock.authorizations))
	}
	if mock.authorizations[0] != "business-token" {
		t.Fatalf("customer call carried %q, want the raw business token", mock.authorizations[0])
	}
	if mock.authorizations[1] != "Bearer business-token" {
		t.Fatalf("key list call carried %q, want the Bearer business token", mock.authorizations[1])
	}
	if mock.authorizations[2] != "Bearer business-token" {
		t.Fatalf("access token call carried %q, want the Bearer business token", mock.authorizations[2])
	}
	if got := mock.accessTokenRequests[0]; got != `{"clientType":"zcode","clientVersion":"4.2.0"}` {
		t.Fatalf("access token body = %s", got)
	}
}

func TestPATTheEnvelopeAcceptsZeroAndTwoHundred(t *testing.T) {
	for _, body := range []string{
		`{"code":0,"data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`,
		`{"code":"0","data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`,
		`{"code":200,"data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`,
		`{"code":"200","data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`,
	} {
		token, lifetime, err := parseAccessToken([]byte(body))
		if err != nil {
			t.Fatalf("access token answer %s: %v", body, err)
		}
		if token != "pat-1" || lifetime != 3600*time.Second {
			t.Fatalf("access token answer %s gave %q/%s", body, token, lifetime)
		}
	}
}

func TestPATAMissingEnableMeansEnabledAndADisabledOneIsRefused(t *testing.T) {
	token, _, err := parseAccessToken([]byte(`{"code":0,"data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`))
	if err != nil || token != "pat-1" {
		t.Fatalf("missing enable: %v (token %q)", err, token)
	}
	_, _, err = parseAccessToken([]byte(`{"code":0,"data":{"enable":false,"accessToken":"pat-1","expiresIn":3600,"expiresAt":1799999999000}}`))
	if !errors.Is(err, ErrLoginRejected) {
		t.Fatalf("disabled access token: %v, want a refused sign-in", err)
	}
}

func TestPATTheCacheExpiryComesFromTheLifetimeNotTheAnswersOwnExpiry(t *testing.T) {
	// The answer states an expiry far in the future; the cache expiry is
	// the issuance's start plus the stated lifetime.
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: fmt.Sprintf(`{"code":0,"data":{"accessToken":"pat-1","expiresIn":3600,"expiresAt":%d}}`, far),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	start := time.Now()
	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	lifetime := fresh.PATExpiresAt.Sub(start)
	if lifetime < 3500*time.Second || lifetime > 3700*time.Second {
		t.Fatalf("cache expiry is %s from the issuance; it must come from the lifetime", lifetime)
	}
}

func TestPATIssuanceMakesTwoImmediateAttemptsOnATransientFailure(t *testing.T) {
	mock := &bigModelMock{
		customerBody:        customerAnswer(),
		keys:                []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody:     accessTokenAnswer("pat-1", 3600, 1799999999000),
		accessTokenFailures: 1,
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.PAT != "pat-1" {
		t.Fatalf("access token = %q", fresh.PAT)
	}
	if mock.accessTokenCalls != 2 {
		t.Fatalf("access token calls = %d, want 2: one failure and one retry", mock.accessTokenCalls)
	}
}

func TestPATIssuanceGivesUpAfterTwoAttempts(t *testing.T) {
	mock := &bigModelMock{
		customerBody:        customerAnswer(),
		keys:                []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody:     accessTokenAnswer("pat-1", 3600, 1799999999000),
		accessTokenFailures: 5,
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	_, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if !errors.Is(err, ErrVendorTransient) {
		t.Fatalf("a failing vendor: %v, want a transient failure", err)
	}
	if mock.accessTokenCalls != 2 {
		t.Fatalf("access token calls = %d, want 2", mock.accessTokenCalls)
	}
}

func TestPATARefusedBusinessTokenAsksForASignIn(t *testing.T) {
	mock := &bigModelMock{
		customerBody:      customerAnswer(),
		keys:              []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody:   accessTokenAnswer("pat-1", 3600, 1799999999000),
		accessTokenStatus: http.StatusUnauthorized,
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))

	_, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if !errors.Is(err, ErrNoLogin) {
		t.Fatalf("a refused business token: %v, want a sign-in to be asked for", err)
	}
}

func TestRefreshPATIsMintedBeforeTheStoredOneExpires(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	// The token is good for another two minutes, but it is inside the
	// refresh margin: the caller refreshes it early.
	creds.PAT = "old-pat"
	creds.PATFingerprint = fingerprint("old-pat")
	creds.PATExpiresAt = time.Now().Add(2 * time.Minute)
	storeCredential(t, db, home, creds)

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.PAT != "pat-1" {
		t.Fatalf("access token = %q, want a newly minted one", fresh.PAT)
	}
	if mock.accessTokenCalls != 1 {
		t.Fatalf("access token calls = %d, want 1", mock.accessTokenCalls)
	}
}

func TestRefreshAFreshTokenIsNotMintedAgain(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.PAT = "good-pat"
	creds.PATFingerprint = fingerprint("good-pat")
	creds.PATExpiresAt = time.Now().Add(time.Hour)
	storeCredential(t, db, home, creds)

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.PAT != "good-pat" {
		t.Fatalf("access token = %q, want the stored one", fresh.PAT)
	}
	if mock.accessTokenCalls != 0 {
		t.Fatalf("access token calls = %d, want 0", mock.accessTokenCalls)
	}
}

func TestRefreshAStillValidTokenSurvivesALaterTransientFailure(t *testing.T) {
	mock := &bigModelMock{
		customerBody:        customerAnswer(),
		keys:                []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody:     accessTokenAnswer("pat-1", 3600, 1799999999000),
		accessTokenFailures: 5,
	}
	withServer(t, mock.handler(t))
	patRetryDelay = 10 * time.Millisecond
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	// The token has not expired yet, but it is inside the refresh margin.
	creds.PAT = "good-pat"
	creds.PATFingerprint = fingerprint("good-pat")
	creds.PATExpiresAt = time.Now().Add(2 * time.Minute)
	storeCredential(t, db, home, creds)

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{})
	if err != nil {
		t.Fatalf("fresh credentials: %v", err)
	}
	if fresh.PAT != "good-pat" {
		t.Fatalf("access token = %q, want the still-valid stored one", fresh.PAT)
	}
}

func TestRefreshAForcedRefreshAdoptsAnAlreadyReplacedToken(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	// The token the caller had was refused has already been replaced.
	creds.PAT = "replacement-pat"
	creds.PATFingerprint = fingerprint("replacement-pat")
	creds.PATExpiresAt = time.Now().Add(time.Hour)
	storeCredential(t, db, home, creds)

	fresh, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{
		Force:               true,
		RejectedFingerprint: fingerprint("refused-pat"),
	})
	if err != nil {
		t.Fatalf("forced refresh: %v", err)
	}
	if fresh.PAT != "replacement-pat" {
		t.Fatalf("access token = %q, want the replacement to be adopted", fresh.PAT)
	}
	if mock.accessTokenCalls != 0 {
		t.Fatalf("access token calls = %d, want 0: the token was already replaced", mock.accessTokenCalls)
	}
}

func TestRefreshTwoConcurrentRefreshesIssueOneToken(t *testing.T) {
	var inFlight int32
	var minted int32
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	// The mock's own handler is wrapped so a slow mint is visible to both
	// callers at once.
	handler := mock.handler(t)
	saveKnobs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/access_tokens") {
			if atomic.AddInt32(&inFlight, 1) > 1 {
				t.Errorf("two access token requests were in flight at once")
			}
			time.Sleep(30 * time.Millisecond)
			atomic.AddInt32(&minted, 1)
			atomic.AddInt32(&inFlight, -1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	zcodeBaseURL = server.URL
	bigModelBaseURL = server.URL
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.PATExpiresAt = time.Now().Add(-time.Hour)
	storeCredential(t, db, home, creds)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{}); err != nil {
				t.Errorf("fresh credentials: %v", err)
			}
		}()
	}
	wg.Wait()
	if atomic.LoadInt32(&minted) != 1 {
		t.Fatalf("access tokens minted = %d, want 1", minted)
	}
}

func TestRefreshALateResultCannotOverwriteANewerRecord(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	newer := signedIn(home)
	newer.JWT = "newer-jwt"
	newer.UpdatedAt = time.Now().UTC()
	storeCredential(t, db, home, newer)

	late := signedIn(home)
	late.JWT = "late-jwt"
	late.UpdatedAt = newer.UpdatedAt.Add(-time.Hour)
	stored, err := storeCredentials(context.Background(), db, home, late)
	if err != nil {
		t.Fatalf("store late credential: %v", err)
	}
	if stored {
		t.Fatal("a late result overwrote a newer sign-in")
	}
	creds, ok, err := loadCredentials(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load credentials: %v (found %v)", err, ok)
	}
	if creds.JWT != "newer-jwt" {
		t.Fatalf("stored JWT = %q, want the newer sign-in", creds.JWT)
	}
}

func TestCredentialConcurrentRefreshesShareOneToken(t *testing.T) {
	mock := &bigModelMock{
		customerBody:    customerAnswer(),
		keys:            []bigModelKey{{ID: "key-1", Name: apiKeyName}},
		accessTokenBody: accessTokenAnswer("pat-1", 3600, 1799999999000),
	}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	creds := signedIn(home)
	creds.PATExpiresAt = time.Now().Add(-time.Hour)
	storeCredential(t, db, home, creds)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: db, Home: home}, CredentialOptions{}); err != nil {
				t.Errorf("fresh credentials: %v", err)
			}
		}()
	}
	wg.Wait()
	if mock.accessTokenCalls != 1 {
		t.Fatalf("access token calls = %d, want 1", mock.accessTokenCalls)
	}
}

func TestCredentialNoSignInAsksForOne(t *testing.T) {
	_, err := EnsureFreshCredentials(context.Background(), subscription.Env{DB: testState(t), Home: t.TempDir()}, CredentialOptions{})
	if !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no sign-in: %v, want a sign-in to be asked for", err)
	}
}

// mustJSON writes one record as the store would.
func mustJSON(t *testing.T, creds zcodeCredential) []byte {
	t.Helper()
	raw, err := json.Marshal(creds)
	if err != nil {
		t.Fatalf("marshal credential: %v", err)
	}
	return raw
}

// readBody reads one request body.
func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	buffer := make([]byte, 4096)
	n, _ := r.Body.Read(buffer)
	return string(buffer[:n])
}

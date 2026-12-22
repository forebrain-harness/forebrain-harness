// startplan_global_test.go proves the Global Start Plan is its own provider
// and its own sign-in inside the zcode plugin: a second subscription beside
// the BigModel one, with its own rule, its own record and the same plan
// machinery.
//
// Every server in here is synthetic and every credential is synthetic: no
// real ZCode endpoint is contacted and no real token is read or written.
package zcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// globalReady is the ready answer as the vendor sent it for provider zai on
// 2026-12-13: no bigmodel section, the OAuth access token under zai.
const globalReady = `{"code":0,"data":{"status":"ready","token":"zcode-jwt-global","user":{"user_id":"user-2","email":"tester@example.test","name":"Tester","avatar":""},"zai":{"access_token":"zai-oauth-access","user_id":"user-2"}}}`

// globalReadyWithoutZai is a ready answer that carries no zai section at all:
// the Global family reads only the token and the account, so it is accepted.
const globalReadyWithoutZai = `{"code":0,"data":{"status":"ready","token":"zcode-jwt-global","user":{"user_id":"user-2","name":"Tester"}}}`

// globalInit is the flow the vendor opens for provider zai: chat.z.ai's
// authorize page.
func globalInit(now time.Time) string {
	return fmt.Sprintf(`{"code":0,"data":{"flow_id":"flow-1","authorize_url":"https://chat.z.ai/api/oauth/authorize?client_id=client_P8X5CMWmlaRO9gyO-KSqtg&redirect_uri=https%%3A%%2F%%2Fzcode.z.ai%%2Fapi%%2Fv1%%2Foauth%%2Fcli%%2Fcallback%%2Fzai&state=abc&response_type=code","expires_at":%d,"poll_interval_sec":1,"server_time":%d}}`, now.Add(5*time.Minute).Unix(), now.Unix())
}

// globalAuthorizeURL is the address inside globalInit: chat.z.ai's page.
const globalAuthorizeURL = "https://chat.z.ai/api/oauth/authorize?client_id=client_P8X5CMWmlaRO9gyO-KSqtg&redirect_uri=https%3A%2F%2Fzcode.z.ai%2Fapi%2Fv1%2Foauth%2Fcli%2Fcallback%2Fzai&state=abc&response_type=code"

// globalOAuthMock is the vendor the Global sign-in tests talk to: the OAuth
// side (init, poll) and the plan's balance side in one server, with what the
// flow asked for recorded.
type globalOAuthMock struct {
	mu         sync.Mutex
	pollBodies []string
	polls      int
	pollStatus int
	pollBearer string
	initCalls  int
	initBody   string
	initBearer string
	// balanceBody and balanceStatus shape the balance answer; balanceCalls
	// counts the balance reads and balanceAuth is the Authorization the
	// last one carried.
	balanceBody   string
	balanceStatus int
	balanceCalls  int
	balanceAuth   string
}

func (m *globalOAuthMock) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/oauth/cli/init", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.initCalls++
		m.initBody = string(body)
		m.initBearer = r.Header.Get(headerAuthorization)
		m.mu.Unlock()
		writeJSON(w, globalInit(time.Now()))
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
		m.pollBearer = r.Header.Get(headerAuthorization)
		m.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
		}
		writeJSON(w, body)
	})
	mux.HandleFunc(startPlanBalancePath, func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.balanceCalls++
		m.balanceAuth = r.Header.Get(headerAuthorization)
		body := m.balanceBody
		status := m.balanceStatus
		m.mu.Unlock()
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"code":401,"msg":"unauthorized"}`))
			return
		}
		writeJSON(w, body)
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`)
	})
	return mux
}

// seenInitBody is the request body the last init carried.
func (m *globalOAuthMock) seenInitBody() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.initBody
}

// seenInitBearer is the Authorization the init carried.
func (m *globalOAuthMock) seenInitBearer() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.initBearer
}

// seenPollBearer is the Authorization the poll carried.
func (m *globalOAuthMock) seenPollBearer() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pollBearer
}

// seenInitCalls counts the init calls.
func (m *globalOAuthMock) seenInitCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.initCalls
}

// seenBalanceCalls counts the balance reads.
func (m *globalOAuthMock) seenBalanceCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.balanceCalls
}

// globalSignedIn is a usable Global sign-in.
func globalSignedIn() zcodeCredential {
	return zcodeCredential{
		Version:   credentialVersion,
		JWT:       "zcode-jwt-global",
		User:      zcodeUser{UserID: "user-2", Name: "Tester"},
		UpdatedAt: time.Now().UTC(),
	}
}

// storeGlobalCredential writes one Global sign-in the way the plugin does.
func storeGlobalCredential(t *testing.T, db *sql.DB, home string, creds zcodeCredential) {
	t.Helper()
	if err := zaiAccount.store.save(context.Background(), db, home, creds); err != nil {
		t.Fatalf("save global credential: %v", err)
	}
}

// globalDocument is the provider document as the Global family reads it: the
// same rules under the vendor's own Global names.
func globalDocument() string {
	document := strings.ReplaceAll(startPlanDocument, `"account:bigmodel-start-plan"`, `"account:zai-start-plan"`)
	document = strings.ReplaceAll(document, `"bigmodel-family"`, `"zai-family"`)
	document = strings.ReplaceAll(document, `"accountType": "bigmodel"`, `"accountType": "zai"`)
	return document
}

// TestStartPlanGlobalRegistersItsOwnProviderAndSignIn proves the Global Start
// Plan is its own provider and its own sign-in inside the zcode plugin, beside
// the BigModel one.
func TestStartPlanGlobalRegistersItsOwnProviderAndSignIn(t *testing.T) {
	if !llm.HasProviderFactory(startPlanGlobalProviderID) {
		t.Error("the Global provider factory was not registered")
	}
	for _, id := range []string{startPlanGlobalProviderID, startPlanProviderID, providerID} {
		found := 0
		for _, sub := range subscription.Registry() {
			if sub.ID() == id {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("the registry holds %d entries for %q, want 1", found, id)
		}
	}
	provider, ok := config.BuiltinProviderByID(startPlanGlobalProviderID)
	if !ok || !provider.LoginBacked || len(provider.Endpoints) != 1 ||
		provider.Endpoints[0].BaseURL != startPlanInferenceEndpoint ||
		provider.Endpoints[0].APIPath != config.APIPathAnthropicMessages {
		t.Fatalf("the Global provider = %+v, want one login-backed Start Plan endpoint", provider)
	}
	// The BigModel entries are untouched: the Global one is beside them.
	bigModel, ok := config.BuiltinProviderByID(startPlanProviderID)
	if !ok || !bigModel.LoginBacked || len(bigModel.Endpoints) != 1 ||
		bigModel.Endpoints[0].BaseURL != startPlanInferenceEndpoint ||
		bigModel.Endpoints[0].APIPath != config.APIPathAnthropicMessages {
		t.Fatalf("the BigModel Start Plan provider = %+v, want it unchanged", bigModel)
	}
	if _, ok := config.BuiltinProviderByID(providerID); !ok {
		t.Fatal("the coding plan's provider is gone")
	}
}

// TestStartPlanGlobalTheRuleResolvesTheSameFourRows proves the vendor's
// Global rule resolves to the same four rows the BigModel one does, and that
// the rule id is what chooses them: the BigModel document resolved under the
// Global rule names nothing.
func TestStartPlanGlobalTheRuleResolvesTheSameFourRows(t *testing.T) {
	var parsed zcodeProviderDocument
	if err := json.Unmarshal([]byte(globalDocument()), &parsed); err != nil {
		t.Fatalf("unmarshal the Global document: %v", err)
	}
	resolution, err := resolveModelsFor(parsed, startPlanGlobalRule)
	if err != nil {
		t.Fatalf("resolve models: %v", err)
	}
	models := resolution.Models
	if len(models) != len(startPlanRows) {
		t.Fatalf("the Global document resolved %d rows, want %d", len(models), len(startPlanRows))
	}
	for index, want := range startPlanRows {
		got := models[index]
		if got.ID != want.ID {
			t.Fatalf("row %d = %q, want %q", index, got.ID, want.ID)
		}
		if got.ContextWindow != want.ContextWindow {
			t.Errorf("%s window = %d, want %d", want.ID, got.ContextWindow, want.ContextWindow)
		}
		if got.MaxOutputTokens != want.MaxOutputTokens {
			t.Errorf("%s output cap = %d, want %d", want.ID, got.MaxOutputTokens, want.MaxOutputTokens)
		}
		if strings.Join(got.Efforts, ",") != strings.Join(want.Efforts, ",") {
			t.Errorf("%s levels = %v, want %v", want.ID, got.Efforts, want.Efforts)
		}
		if got.DefaultEffort != want.DefaultEffort {
			t.Errorf("%s default level = %q, want %q", want.ID, got.DefaultEffort, want.DefaultEffort)
		}
		for kind, wantAnswer := range map[string]bool{
			"image": want.Image, "video": want.Video, "pdf": want.PDF, "audio": want.Audio,
		} {
			if got.Modalities[llm.Modality(kind)] != wantAnswer {
				t.Errorf("%s %s = %v, want %v", want.ID, kind, got.Modalities[llm.Modality(kind)], wantAnswer)
			}
		}
		for name, answer := range map[string]*bool{
			"tools": got.SupportsToolCall, "web search": got.SupportsNativeWebSearch,
			"mid-conversation system": got.SupportsMidConversationSystem, "json schema": got.SupportsJSONSchemaOutput,
		} {
			if answer == nil {
				t.Errorf("%s says nothing about %s", want.ID, name)
				continue
			}
			wantAnswer := name != "json schema"
			if *answer != wantAnswer {
				t.Errorf("%s %s = %v, want %v", want.ID, name, *answer, wantAnswer)
			}
		}
	}
	// The negative control: the rule id is what chooses the rows. The
	// BigModel document names no Global provider, so the Global rule
	// resolves to nothing.
	var bigModelDocument zcodeProviderDocument
	if err := json.Unmarshal([]byte(startPlanDocument), &bigModelDocument); err != nil {
		t.Fatalf("unmarshal the BigModel document: %v", err)
	}
	none, err := resolveModelsFor(bigModelDocument, startPlanGlobalRule)
	if !errors.Is(err, ErrMalformedResponse) || len(none.Models) != 0 {
		t.Fatalf("the BigModel document under the Global rule resolved %d rows (err %v), want none: the rule id chooses the rows", len(none.Models), err)
	}
}

// TestStartPlanGlobalTheSignInAsksTheVendorForZai proves the Global sign-in
// is the same polling OAuth started for the vendor's other provider name, and
// that its record lands in the Global store.
func TestStartPlanGlobalTheSignInAsksTheVendorForZai(t *testing.T) {
	mock := &globalOAuthMock{pollBodies: []string{globalReady}}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	env := subscription.Env{DB: db, Home: home}

	login, err := newLogin(context.Background(), env, zaiAccount)
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got != globalAuthorizeURL {
		t.Fatalf("authorize URL = %q, want chat.z.ai's %q", got, globalAuthorizeURL)
	}
	if err := login.Wait(context.Background(), env); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got := mock.seenInitBody(); got != `{"provider":"zai"}` {
		t.Fatalf("the init asked the vendor for %s, want the zai provider alone", got)
	}
	if bearer := mock.seenInitBearer(); bearer == "" || mock.seenPollBearer() != bearer {
		t.Fatalf("the poll carried %q, want the init's own secret %q", mock.seenPollBearer(), bearer)
	}
	creds, ok, err := zaiAccount.store.load(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load the Global record: %v (found %v)", err, ok)
	}
	if creds.JWT != "zcode-jwt-global" || creds.User.UserID != "user-2" {
		t.Fatalf("the Global record = %+v; the sign-in was not stored", creds)
	}
}

// TestStartPlanGlobalTheSignInKeepsOnlyTheSessionToken proves the Global
// record holds the session token alone: no business token is read out of the
// answer, none is stored, and the file is as careful with it as the BigModel
// one is with its own.
func TestStartPlanGlobalTheSignInKeepsOnlyTheSessionToken(t *testing.T) {
	mock := &globalOAuthMock{pollBodies: []string{globalReady}}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	env := subscription.Env{DB: db, Home: home}

	login, err := newLogin(context.Background(), env, zaiAccount)
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	defer login.Cancel()
	if err := login.Wait(context.Background(), env); err != nil {
		t.Fatalf("wait: %v", err)
	}
	creds, ok, err := zaiAccount.store.load(context.Background(), db, home)
	if err != nil || !ok {
		t.Fatalf("load the Global record: %v (found %v)", err, ok)
	}
	if creds.BusinessToken != "" || creds.BusinessRefreshToken != "" {
		t.Fatalf("the Global record carries a business token (%q/%q), want the session token alone", creds.BusinessToken, creds.BusinessRefreshToken)
	}
	raw, err := os.ReadFile(zaiAccount.store.path(home))
	if err != nil {
		t.Fatalf("read the Global credential file: %v", err)
	}
	if strings.Contains(string(raw), "zai-oauth-access") {
		t.Error("the OAuth access token the Start Plan never spends landed in the record")
	}
	info, err := os.Stat(zaiAccount.store.path(home))
	if err != nil {
		t.Fatalf("stat the Global credential file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the Global credential file is %o, want 0600", info.Mode().Perm())
	}
	// The state store holds the Global section alone, and the BigModel file
	// was never written.
	store := (&state.ConfigStore{DB: db})
	if stored, err := store.LoadCredential(context.Background(), zaiAccount.store.section); err != nil || len(stored) == 0 {
		t.Errorf("the Global section in the state store = %q (err %v), want the sign-in there", stored, err)
	}
	if stored, err := store.LoadCredential(context.Background(), bigModelStore.section); err != nil || len(stored) != 0 {
		t.Errorf("the BigModel section in the state store = %q (err %v), want none: the Global sign-in never wrote it", stored, err)
	}
	if _, err := os.Stat(bigModelStore.path(home)); !os.IsNotExist(err) {
		t.Errorf("the BigModel credential file exists (stat err %v), want none", err)
	}

	// A ready answer with no zai section at all is accepted the same way:
	// the Global family reads only the token and the account.
	mock2 := &globalOAuthMock{pollBodies: []string{globalReadyWithoutZai}}
	withServer(t, mock2.handler(t))
	db2 := testState(t)
	home2 := t.TempDir()
	login2, err := newLogin(context.Background(), subscription.Env{DB: db2, Home: home2}, zaiAccount)
	if err != nil {
		t.Fatalf("start the second login: %v", err)
	}
	defer login2.Cancel()
	if err := login2.Wait(context.Background(), subscription.Env{DB: db2, Home: home2}); err != nil {
		t.Fatalf("the ready answer without a zai section was refused: %v", err)
	}
	creds2, ok, err := zaiAccount.store.load(context.Background(), db2, home2)
	if err != nil || !ok || creds2.JWT != "zcode-jwt-global" {
		t.Fatalf("the record without a zai section = %v (found %v, err %v), want the session token stored", creds2, ok, err)
	}
}

// TestStartPlanGlobalTheStoresDoNotAnswerForEachOther proves one family's
// sign-in never answers for the other's: with only the BigModel record on the
// machine the Global sign-in really runs, and with only the Global record the
// BigModel sign-in is missing.
func TestStartPlanGlobalTheStoresDoNotAnswerForEachOther(t *testing.T) {
	ctx := context.Background()
	// Only the BigModel record: the Global Start must not hand back a
	// finished sign-in — it asks the vendor for a flow of its own.
	mock := &globalOAuthMock{balanceBody: balanceAnswer(1790000000, "", "")}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, signedIn(home))
	env := subscription.Env{DB: db, Home: home}
	login, err := (startPlanSubscription{family: startPlanGlobal}).Start(ctx, env, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("the Global Start with only a BigModel record = %v, want a real sign-in", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got != globalAuthorizeURL {
		t.Fatalf("the authorize URL = %q, want chat.z.ai's: the Global sign-in did not run", got)
	}
	if calls := mock.seenInitCalls(); calls != 1 {
		t.Errorf("the vendor was asked for %d flows, want 1", calls)
	}
	if calls := mock.seenBalanceCalls(); calls != 0 {
		t.Errorf("the Global sign-in read the BigModel record's balance %d times, want 0", calls)
	}

	// Only the Global record: the BigModel sign-in is missing, the Global
	// one is usable.
	db2 := testState(t)
	home2 := t.TempDir()
	storeGlobalCredential(t, db2, home2, globalSignedIn())
	env2 := subscription.Env{DB: db2, Home: home2}
	if probe := (startPlanSubscription{}).Probe(ctx, env2); probe.State != turn.SignInMissing {
		t.Errorf("the BigModel probe with only a Global record = %v, want missing", probe.State)
	}
	probe := (startPlanSubscription{family: startPlanGlobal}).Probe(ctx, env2)
	if probe.State != turn.SignInUsable {
		t.Errorf("the Global probe with its own record = %v (err %v), want usable", probe.State, probe.Err)
	}
	if calls := mock.seenBalanceCalls(); calls != 1 {
		t.Errorf("the balance was read %d times, want the Global probe's one read", calls)
	}
}

// TestStartPlanGlobalTheSignInAlwaysStartsItsOwnFlow proves the Global
// sign-in begins a fresh flow even when the store already holds a Global
// credential: the surfaces reuse a stored login through Probe ("Continue with
// this account"), while Start is what switching accounts and signing in again
// call — reusing the stored record there would silently keep the old account.
func TestStartPlanGlobalTheSignInAlwaysStartsItsOwnFlow(t *testing.T) {
	ctx := context.Background()
	mock := &globalOAuthMock{balanceBody: balanceAnswer(1790000000, "", "")}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeGlobalCredential(t, db, home, globalSignedIn())
	env := subscription.Env{DB: db, Home: home}

	login, err := (startPlanSubscription{family: startPlanGlobal}).Start(ctx, env, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start = %v, want a new sign-in flow", err)
	}
	defer login.Cancel()
	if got := login.AuthorizeURL(); got != globalAuthorizeURL {
		t.Fatalf("the authorize URL = %q, want chat.z.ai's %q: the stored credential was reused", got, globalAuthorizeURL)
	}
	if calls := mock.seenInitCalls(); calls != 1 {
		t.Errorf("the vendor was asked for %d flows, want 1", calls)
	}
	if calls := mock.seenBalanceCalls(); calls != 0 {
		t.Errorf("the balance was read %d times, want 0: Start does not decide reuse", calls)
	}
}

// TestStartPlanGlobalTheOffersNoteReadsItsOwnStore proves each Start Plan
// family explains an empty offers list from its own record, never the other
// family's.
func TestStartPlanGlobalTheOffersNoteReadsItsOwnStore(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	bigModel := signedIn(home)
	bigModel.StartPlan = &zcodeStartPlanSnapshot{NoPlan: true, SeenAt: time.Now().UTC()}
	storeCredential(t, db, home, bigModel)
	global := globalSignedIn()
	global.StartPlan = &zcodeStartPlanSnapshot{
		Name:   "ZCODE WEEKEND BUILD",
		SeenAt: time.Now().UTC(),
		Models: []zcodeStartPlanModel{{Model: "GLM-5.4", Capability: "model:glm-5.4", Available: 0}},
	}
	storeGlobalCredential(t, db, home, global)
	env := subscription.Env{DB: db, Home: home}

	en, zh := (startPlanSubscription{family: startPlanGlobal}).OffersNote(context.Background(), env)
	if !strings.Contains(en, "No Start Plan model has quota") || !strings.Contains(zh, "可用额度") {
		t.Fatalf("the Global note = (%q, %q), want the Global record's quota answer", en, zh)
	}
	en, zh = (startPlanSubscription{}).OffersNote(context.Background(), env)
	if !strings.Contains(en, "no active Start Plan") || !strings.Contains(zh, "没有可用的 Start Plan") {
		t.Fatalf("the BigModel note = (%q, %q), want the BigModel record's no-plan answer", en, zh)
	}
}

// TestStartPlanGlobalTheSignOutRemovesOnlyItsOwnRecord proves a sign-out
// clears its family's record alone: the other family's sign-in survives it.
func TestStartPlanGlobalTheSignOutRemovesOnlyItsOwnRecord(t *testing.T) {
	ctx := context.Background()
	build := func(t *testing.T) (*sql.DB, string) {
		t.Helper()
		db := testState(t)
		home := t.TempDir()
		storeCredential(t, db, home, signedIn(home))
		storeGlobalCredential(t, db, home, globalSignedIn())
		return db, home
	}
	check := func(t *testing.T, db *sql.DB, home string, wantBigModel, wantGlobal bool) {
		t.Helper()
		_, bigModelOK, err := bigModelStore.load(ctx, db, home)
		if err != nil || bigModelOK != wantBigModel {
			t.Errorf("the BigModel record after the sign-out = %v (err %v), want %v", bigModelOK, err, wantBigModel)
		}
		_, globalOK, err := zaiAccount.store.load(ctx, db, home)
		if err != nil || globalOK != wantGlobal {
			t.Errorf("the Global record after the sign-out = %v (err %v), want %v", globalOK, err, wantGlobal)
		}
	}
	db, home := build(t)
	env := subscription.Env{DB: db, Home: home}
	if err := (startPlanSubscription{family: startPlanGlobal}).Logout(ctx, env); err != nil {
		t.Fatalf("the Global Logout = %v, want no error", err)
	}
	check(t, db, home, true, false)

	db2, home2 := build(t)
	env2 := subscription.Env{DB: db2, Home: home2}
	if err := (startPlanSubscription{}).Logout(ctx, env2); err != nil {
		t.Fatalf("the BigModel Logout = %v, want no error", err)
	}
	check(t, db2, home2, false, true)
}

// TestStartPlanGlobalTransportReadsTheGlobalStore proves the Start Plan
// transport reads the record its own store names: the BigModel record does
// not answer for a Global transport, and the request it sends is shaped
// exactly like the domestic one.
func TestStartPlanGlobalTransportReadsTheGlobalStore(t *testing.T) {
	v := newStartPlanTransportServer(t)
	db := testState(t)
	home := t.TempDir()
	// Only the BigModel record is on the machine: a Global transport has
	// nothing to read.
	storeCredential(t, db, home, signedIn(home))
	global := newStartPlanTransport(home, db, v.server.URL, 32000, "", defaultModelEffort, zaiAccount.store)
	_, err := doStartPlanRequest(t, global, context.Background(), inferenceBody())
	if !errors.Is(err, ErrNoLogin) {
		t.Fatalf("the Global transport with only a BigModel record = %v, want no login", err)
	}
	if seen := v.seen(); len(seen) != 0 {
		t.Fatalf("the endpoint saw %d requests, want 0: nothing went out without a record", len(seen))
	}

	// The Global record answers: the request carries the Global JWT, no key
	// header and no signature.
	storeGlobalCredential(t, db, home, globalSignedIn())
	resp, err := doStartPlanRequest(t, global, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	resp.Body.Close()

	// The domestic transport, the same fixture, the BigModel record.
	domesticDB := testState(t)
	domesticHome := t.TempDir()
	storeCredential(t, domesticDB, domesticHome, signedIn(domesticHome))
	domestic := newStartPlanTransport(domesticHome, domesticDB, v.server.URL, 32000, "", defaultModelEffort, bigModelStore)
	resp, err = doStartPlanRequest(t, domestic, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("domestic round trip: %v", err)
	}
	resp.Body.Close()

	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the endpoint saw %d requests, want the Global one and the domestic one", len(seen))
	}
	globalHeader, domesticHeader := seen[0].Header, seen[1].Header
	if got := globalHeader.Get(headerAuthorization); got != "Bearer zcode-jwt-global" {
		t.Errorf("the Global request carried %q, want the Global record's own JWT", got)
	}
	if got := domesticHeader.Get(headerAuthorization); got != "Bearer zcode-jwt" {
		t.Errorf("the domestic request carried %q, want the BigModel record's own JWT", got)
	}
	// The header names are the same set: the Global request is the
	// domestic request with another credential.
	if want, got := headerNames(domesticHeader), headerNames(globalHeader); strings.Join(want, "\n") != strings.Join(got, "\n") {
		t.Errorf("the Global request's headers = %v, want the domestic set %v", got, want)
	}
	// The deterministic ones carry the same values on both.
	for _, name := range []string{
		headerUserAgent, headerReferer, headerAppVersion, headerTitle,
		headerReleaseChannel, headerAgent, headerQuerySource, headerSessionType,
		headerAnthropicVer, headerContentType,
		headerPlatform, headerOSCategory, headerOSVersion, headerLanguage, headerTimezone,
	} {
		if globalHeader.Get(name) != domesticHeader.Get(name) {
			t.Errorf("%s = %q on the Global request and %q on the domestic one, want the same", name, globalHeader.Get(name), domesticHeader.Get(name))
		}
	}
	// The attribution ids are generated per request or per transport: they
	// are present, never compared.
	for _, name := range []string{headerRequestID, headerQueryID, headerTraceID, headerSessionID} {
		if strings.TrimSpace(globalHeader.Get(name)) == "" {
			t.Errorf("%s is empty on the Global request", name)
		}
	}
	// No key header, no signature, no device header: the official Start
	// Plan request carries none of them.
	for _, name := range []string{
		headerAPIKey, headerDeviceMid,
		headerClientSig, headerClientPow, headerAppID, headerClientNonce, headerClientTs,
		headerClientVersion,
	} {
		if got := globalHeader.Get(name); got != "" {
			t.Errorf("%s = %q; the Global request carries none", name, got)
		}
	}
}

// headerNames answers a header set's names in one stable order.
func headerNames(header http.Header) []string {
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

// sortStrings sorts in place, so the comparison above cannot depend on map
// order.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// TestStartPlanGlobalTheOffersCarryTheGlobalFacts proves the offers name the
// Global plan, its endpoint and the four models it holds, and that the rows
// the subscription writes carry the Global id as their source.
func TestStartPlanGlobalTheOffersCarryTheGlobalFacts(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	storeGlobalCredential(t, db, home, globalSignedIn())
	env := subscription.Env{DB: db, Home: home}
	offers, err := (startPlanSubscription{family: startPlanGlobal}).Offers(context.Background(), env)
	if err != nil {
		t.Fatalf("Offers: %v", err)
	}
	if len(offers) != 4 {
		t.Fatalf("the offers hold %d models, want 4", len(offers))
	}
	want := []string{"GLM-5.4", "GLM-5.3-Flash", "GLM-5.2", "GLM-5-Turbo"}
	for index, offer := range offers {
		if offer.Model != want[index] {
			t.Errorf("offer %d = %q, want %q", index, offer.Model, want[index])
		}
		if offer.Subscription != startPlanGlobalProviderID || offer.Provider != startPlanGlobalProviderID {
			t.Errorf("%s is filed under %q/%q, want the Global plan's own provider", offer.Model, offer.Subscription, offer.Provider)
		}
		if offer.Plan != "start-plan" {
			t.Errorf("%s's plan = %q, want start-plan", offer.Model, offer.Plan)
		}
		if offer.PlanLabel != startPlanGlobalLabel {
			t.Errorf("%s's plan label = %q, want %q", offer.Model, offer.PlanLabel, startPlanGlobalLabel)
		}
		if offer.BaseURL != startPlanInferenceEndpoint {
			t.Errorf("%s's base URL = %q, want %q", offer.Model, offer.BaseURL, startPlanInferenceEndpoint)
		}
		if offer.APIPath != config.APIPathAnthropicMessages {
			t.Errorf("%s's api path = %q, want %q", offer.Model, offer.APIPath, config.APIPathAnthropicMessages)
		}
	}
	if !offers[0].Default || offers[0].Model != startPlanDefaultModelID {
		t.Errorf("the default = %q, want %q", offers[0].Model, startPlanDefaultModelID)
	}
	if got := offers[0].ContextWindow; got != 1000000 {
		t.Errorf("GLM-5.4 context window = %d, want 1000000", got)
	}
	ids, err := (startPlanSubscription{family: startPlanGlobal}).Provision(context.Background(), env, offers, subscription.ProvisionOptions{})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if len(ids) != len(offers) {
		t.Fatalf("Provision wrote %d rows, want %d", len(ids), len(offers))
	}
	row, ok, err := process.LLMModelHeld(context.Background(), db, startPlanGlobalProviderID, "GLM-5.4", startPlanInferenceEndpoint, config.APIPathAnthropicMessages)
	if err != nil || !ok {
		t.Fatalf("the written GLM-5.4 row = %v (found %v, err %v), want it held", row, ok, err)
	}
	if row.Source != startPlanGlobalProviderID {
		t.Errorf("the row's source = %q, want the Global id", row.Source)
	}
	if row.CapContextWindow == nil || *row.CapContextWindow != 1000000 {
		t.Errorf("the row's context window cap = %v, want 1000000", row.CapContextWindow)
	}
}

// TestStartPlanGlobalRowsBackedAndUsageReadTheGlobalSnapshot proves the
// Global family's usage and vouching read the snapshot cached in the Global
// record: the account of 2026-12-13 held two plans, so GLM-5.4 answers twice,
// and a family with no read of its own stays without a snapshot.
func TestStartPlanGlobalRowsBackedAndUsageReadTheGlobalSnapshot(t *testing.T) {
	mock := &globalOAuthMock{balanceBody: balanceAnswer(1790000000,
		startPlanBalancePlan("zcode-v3-start-plan-1211-1", "ZCODE WEEKEND BUILD", "active", 1790100000)+","+startPlanBalancePlan("zcode-v3-start-plan-0817", "ZCode Start Plan", "active", 1790200000),
		startPlanBalanceBucket("GLM-5.4", []string{"model:GLM-5.4"}, 100000000, 0, 1790050000)+","+startPlanBalanceBucket("GLM-5.4", []string{"model:GLM-5.4"}, 3000000, 2000000, 1790150000)+","+startPlanBalanceBucket("GLM-5.3-Flash", []string{"model:GLM-5.3-Flash"}, 5000000, 5000000, 1790150000),
	)}
	withServer(t, mock.handler(t))
	db := testState(t)
	home := t.TempDir()
	storeGlobalCredential(t, db, home, globalSignedIn())
	env := subscription.Env{DB: db, Home: home}

	usage, held, err := (startPlanSubscription{family: startPlanGlobal}).Usage(context.Background(), env)
	if err != nil || !held {
		t.Fatalf("Usage = %v (held %v), want the plan's buckets", err, held)
	}
	if len(usage.Models) != 3 {
		t.Fatalf("the usage holds %d rows, want one per bucket", len(usage.Models))
	}
	wantOrder := []string{"GLM-5.4", "GLM-5.4", "GLM-5.3-Flash"}
	for index, want := range wantOrder {
		if usage.Models[index].Model != want {
			t.Errorf("usage row %d = %q, want %q: the vendor's own order", index, usage.Models[index].Model, want)
		}
	}
	// The snapshot went into the Global record alone.
	creds, ok, err := zaiAccount.store.load(context.Background(), db, home)
	if err != nil || !ok || creds.StartPlan == nil || len(creds.StartPlan.Models) != 3 {
		t.Fatalf("the Global record after the read holds snapshot %v (found %v, err %v), want 3 buckets", creds.StartPlan, ok, err)
	}
	bigModelCreds, bigModelOK, err := bigModelStore.load(context.Background(), db, home)
	if err != nil {
		t.Fatalf("load the BigModel record: %v", err)
	}
	if bigModelOK && bigModelCreds.StartPlan != nil {
		t.Errorf("the BigModel record carries a snapshot (%v); the Global read never wrote there", bigModelCreds.StartPlan)
	}

	// The vouching table reads the same snapshot: the covered models answer
	// yes, the one no bucket meters answers no.
	rows := []state.LLMModel{
		{ID: "row-54", Provider: startPlanGlobalProviderID, Model: "GLM-5.4", Source: startPlanGlobalProviderID, SourcePlan: "start-plan"},
		{ID: "row-53", Provider: startPlanGlobalProviderID, Model: "GLM-5.3-Flash", Source: startPlanGlobalProviderID, SourcePlan: "start-plan"},
		{ID: "row-52", Provider: startPlanGlobalProviderID, Model: "GLM-5.2", Source: startPlanGlobalProviderID, SourcePlan: "start-plan"},
	}
	backed, sure := (startPlanSubscription{family: startPlanGlobal}).RowsBacked(context.Background(), env, rows)
	if !sure {
		t.Fatal("the subscription could not vouch for its own rows")
	}
	wantBacked := map[string]bool{"row-54": true, "row-53": true, "row-52": false}
	for id, want := range wantBacked {
		if got, ok := backed[id]; !ok || got != want {
			t.Errorf("%s backed = %v (present %v), want %v", id, got, ok, want)
		}
	}
}

// TestStartPlanGlobalTheOffersComeThroughTheGlobalRecord proves the offers'
// model listing is read with the Global record: the document it can reach
// resolves the live rows, and a machine with only the BigModel record falls
// back to the shipped table.
func TestStartPlanGlobalTheOffersComeThroughTheGlobalRecord(t *testing.T) {
	var releaseURL string
	var authorization string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/client/configs", func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"configs":{"builtin_provider_config_json":%q}}}`, releaseURL))
	})
	mux.HandleFunc("/global-provider.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, globalDocument())
	})
	server := withTLSServer(t, mux)
	releaseURL = server.URL + "/global-provider.json"

	// Only the Global record: the live document is read with its JWT, and
	// the four rows it resolves carry no shipped-table mark.
	db := testState(t)
	home := t.TempDir()
	storeGlobalCredential(t, db, home, globalSignedIn())
	offers, err := (startPlanSubscription{family: startPlanGlobal}).Offers(context.Background(), subscription.Env{DB: db, Home: home})
	if err != nil {
		t.Fatalf("Offers: %v", err)
	}
	if len(offers) != 4 {
		t.Fatalf("the offers hold %d models, want 4", len(offers))
	}
	for _, offer := range offers {
		if offer.FromStaticList {
			t.Errorf("%s says it came from the shipped table; the Global record read the live document", offer.Model)
		}
	}
	if authorization != "zcode-jwt-global" {
		t.Errorf("the client configuration was read with %q, want the raw Global token", authorization)
	}

	// Only the BigModel record: the Global family has no sign-in of its own
	// to read the document with, so the shipped table answers.
	db2 := testState(t)
	home2 := t.TempDir()
	storeCredential(t, db2, home2, signedIn(home2))
	offers2, err := (startPlanSubscription{family: startPlanGlobal}).Offers(context.Background(), subscription.Env{DB: db2, Home: home2})
	if err != nil {
		t.Fatalf("Offers with only a BigModel record: %v", err)
	}
	if len(offers2) != 4 {
		t.Fatalf("the fallback offers hold %d models, want 4", len(offers2))
	}
	for _, offer := range offers2 {
		if !offer.FromStaticList {
			t.Errorf("%s does not say it came from the shipped table", offer.Model)
		}
	}
}

// TestStartPlanGlobalTheFactoryReadsTheGlobalRecord proves the registered
// factory builds the Start Plan client on the Global record: a request through
// it spends the Global JWT, and a machine with only the BigModel record gets
// no login.
func TestStartPlanGlobalTheFactoryReadsTheGlobalRecord(t *testing.T) {
	// The factory drives the Anthropic client, and the client reads a
	// stream: the fixture answers the way the endpoint does.
	var mu sync.Mutex
	var requests []recordedRequest
	stream := http.NewServeMux()
	stream.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeStartPlanSSEEvent(w, "message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"GLM-5.4","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`)
		writeStartPlanSSEEvent(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		writeStartPlanSSEEvent(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`)
		writeStartPlanSSEEvent(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeStartPlanSSEEvent(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}`)
		writeStartPlanSSEEvent(w, "message_stop", `{"type":"message_stop"}`)
	})
	server := httptest.NewServer(stream)
	t.Cleanup(server.Close)
	saveKnobs(t)

	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	// Only the BigModel record: the factory reads the Global store and
	// finds nothing.
	storeCredential(t, nil, home, signedIn(home))
	client, built, err := llm.BuildProviderLLM(llm.ProviderLLMRequest{Provider: startPlanGlobalProviderID, Model: "GLM-5.4", BaseURL: server.URL, MaxOutputTokens: 1024})
	if err != nil || !built {
		t.Fatalf("BuildProviderLLM = %v (built %v), want the Global factory", err, built)
	}
	_, err = client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if !errors.Is(err, ErrNoLogin) {
		t.Fatalf("Execute with only a BigModel record = %v, want no login", err)
	}
	if seen := factorySeen(t, &mu, &requests); len(seen) != 0 {
		t.Fatalf("the endpoint saw %d requests, want 0", len(seen))
	}

	// The Global record answers: the request goes out with its JWT.
	storeGlobalCredential(t, nil, home, globalSignedIn())
	result, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute with the Global record: %v", err)
	}
	if result == nil || result.Message == nil {
		t.Fatal("the request went out but no answer came back")
	}
	seen := factorySeen(t, &mu, &requests)
	if len(seen) != 1 {
		t.Fatalf("the endpoint saw %d requests, want 1", len(seen))
	}
	if got := seen[0].Header.Get(headerAuthorization); got != "Bearer zcode-jwt-global" {
		t.Errorf("the request carried %q, want the Global record's own JWT", got)
	}
}

// factorySeen answers the requests the factory test's endpoint saw.
func factorySeen(t *testing.T, mu *sync.Mutex, requests *[]recordedRequest) []recordedRequest {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	out := make([]recordedRequest, len(*requests))
	copy(out, *requests)
	return out
}

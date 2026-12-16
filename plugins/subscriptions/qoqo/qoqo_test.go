// qoqo_test.go pins the plugin against the golden vectors captured from the
// official client's qoder_auth_wasm (the vectors carry no real credential
// material) and drives the sign-in surface against synthetic local servers
// with temp-dir homes — the owner's real QoQo install, its vault and any real
// pool card are never read, written or dialed here.
package qoqo

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// --- test seams -------------------------------------------------------------

// withGateway points GatewayBaseURL at one test server and makes the proxy
// transport dial it directly for the length of the test: the plugin's requests
// never leave the loopback interface.
func withGateway(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	previousGateway, previousInfer, previousTransport := GatewayBaseURL, InferBaseURL, proxyTransport
	GatewayBaseURL, InferBaseURL = server.URL, server.URL
	proxyTransport = func(string) http.RoundTripper {
		if transport := server.Client().Transport; transport != nil {
			return transport
		}
		return http.DefaultTransport
	}
	t.Cleanup(func() {
		GatewayBaseURL, InferBaseURL, proxyTransport = previousGateway, previousInfer, previousTransport
		server.Close()
	})
	return server
}

// writeQoQoConfig writes a synthetic QoQo config.json under a temp dir and
// points QOQO_STATE at it, so no test ever reads the real local install.
func writeQoQoConfig(t *testing.T, proxyHost string, proxyPort int, enable, cnMode bool) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("QOQO_STATE", dir)
	raw, err := json.Marshal(map[string]any{
		"proxy_host":      proxyHost,
		"proxy_port":      proxyPort,
		"enable_proxy":    enable,
		"cn_mode_enabled": cnMode,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// testState opens a throwaway state database the sign-in can live in.
func testState(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(dir, "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// storedSignIn writes a synthetic sign-in into the home (and the DB when one
// is given). The proxy URL is a placeholder: withGateway replaces the proxy
// transport, so it is never dialed.
func storedSignIn(t *testing.T, db *sql.DB, home string) SignIn {
	t.Helper()
	signIn := SignIn{ProxyURL: "http://127.0.0.1:1", ObtainedAt: time.Now().UTC()}
	if err := saveSignIn(context.Background(), db, home, signIn); err != nil {
		t.Fatalf("save the sign-in: %v", err)
	}
	return signIn
}

// --- crypto: the WASM golden vectors ----------------------------------------

func TestCryptoCredentialEncryptGoldenVector(t *testing.T) {
	got, err := CredentialEncrypt("hello world", "0123456789abcdef")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if want := "wem0Upqsl5MBD0Z39jWO/g=="; got != want {
		t.Fatalf("CredentialEncrypt = %q, want %q (WASM vector)", got, want)
	}
	back, err := CredentialDecrypt(got, "0123456789abcdef")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if back != "hello world" {
		t.Fatalf("CredentialDecrypt = %q", back)
	}
	if _, err := CredentialDecrypt("!!!not-base64!!!", "0123456789abcdef"); err == nil {
		t.Fatal("garbage base64 must fail")
	}
	if _, err := CredentialEncrypt("x", "short"); err == nil {
		t.Fatal("a key that is not 16 bytes must fail")
	}
}

func TestCryptoRuntimeAuthInputFieldOrderIsTheWasmOne(t *testing.T) {
	raw, err := json.Marshal(RuntimeAuthInput{
		UID:              "u1",
		SecurityOAuthTok: "tok",
		OrganizationID:   "org",
		OrganizationTags: []string{"a", "b"},
		DataPolicyAgreed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{`"uid"`, `"security_oauth_token"`, `"organization_id"`, `"organization_tags"`, `"data_policy_agreed"`}
	at := -1
	for _, key := range wantOrder {
		next := strings.Index(string(raw), key)
		if next <= at {
			t.Fatalf("field order %s is not the WASM order: %s", key, raw)
		}
		at = next
	}
	// omitempty: an empty org leaves the keys out entirely.
	lean, _ := json.Marshal(RuntimeAuthInput{UID: "u1", SecurityOAuthTok: "tok", DataPolicyAgreed: true})
	if strings.Contains(string(lean), "organization") {
		t.Fatalf("empty organization fields must be omitted: %s", lean)
	}
}

func TestCryptoGenerateRuntimeAuthFieldsShape(t *testing.T) {
	info, key, err := GenerateRuntimeAuthFields(RuntimeAuthInput{
		UID: "u1", SecurityOAuthTok: "tok", DataPolicyAgreed: true,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if info == "" {
		t.Fatal("encrypt_user_info is empty")
	}
	// RSA-1024 output is 128 bytes -> 172 base64 characters: the sealed key
	// has exactly that shape.
	if len(key) != 172 {
		t.Fatalf("sealed key length = %d, want 172 (RSA-1024 base64)", len(key))
	}
	if _, err := base64.StdEncoding.DecodeString(key); err != nil {
		t.Fatalf("sealed key is not base64: %v", err)
	}
	// Two calls seal with fresh one-time keys: the same input yields
	// different fields.
	info2, key2, _ := GenerateRuntimeAuthFields(RuntimeAuthInput{UID: "u1", SecurityOAuthTok: "tok", DataPolicyAgreed: true})
	if info == info2 || key == key2 {
		t.Fatal("runtime auth fields must be per-call random")
	}
}

const encodePayloadGoldenInput = `{"request_id":"req-1","session_id":"sess-1","messages":[{"role":"user","content":"hi"}],"model_config":{"key":"qmodel_38max","source":"system"}}`

const encodePayloadGoldenOutput = "u(QOPSN*lEr*P(FQBMn*NS.bDHFrx^VIuSgIB*f*N(W.NOjLBMn*NkL^JHFtBE.WN(gEDxV*lLtXBEKbuHa*l*K.N(FYB*f*#(WhJHFhJoByBOi)BE.JGoKtu(CLugWMmYKYDxg.Dxjwx(LzBMn*NOF%G@T*GoK^Dxj^PSWhx(LzBMn*N(F^NYw%B*f*uSF^"

func TestCryptoEncodePayloadGoldenVector(t *testing.T) {
	if got := EncodePayload([]byte(encodePayloadGoldenInput)); got != encodePayloadGoldenOutput {
		t.Fatalf("EncodePayload golden vector mismatch:\n got %s\nwant %s", got, encodePayloadGoldenOutput)
	}
}

func TestCryptoPayloadRoundTripAllLengths(t *testing.T) {
	// 0..100 arbitrary lengths, as the WASM comparison did.
	for n := 0; n <= 100; n++ {
		plain := make([]byte, n)
		for i := range plain {
			plain[i] = byte((i*31 + n) % 256)
		}
		encoded := EncodePayload(plain)
		back, err := DecodePayload(encoded)
		if err != nil {
			t.Fatalf("len %d decode: %v", n, err)
		}
		if string(back) != string(plain) {
			t.Fatalf("len %d round trip mismatch", n)
		}
	}
	// A plain-JSON body passes through untouched (the server sometimes
	// answers unencoded).
	plain := `{"a":1}`
	back, err := DecodePayload(plain)
	if err != nil || string(back) != plain {
		t.Fatalf("plain JSON passthrough = %q err=%v", back, err)
	}
}

func TestCryptoSignCosyBearerGoldenVectors(t *testing.T) {
	// POST vector: the preimage the WASM hashed, with its exact parts.
	requestID := "31313131-3131-4131-b131-313131313131"
	bearer := SignCosyBearer(requestID, "INFO_VAL", "KEY_VAL", "1700000000",
		encodePayloadGoldenOutput, "/api/v2/service/pro/sse/agent_chat_generation")

	goldenB64 := "eyJ2ZXJzaW9uIjoidjEiLCJyZXF1ZXN0SWQiOiIzMTMxMzEzMS0zMTMxLTQxMzEtYjEzMS0zMTMxMzEzMTMxMzEiLCJpbmZvIjoiSU5GT19WQUwiLCJjb3N5VmVyc2lvbiI6IjEuMS43OS1ob3RmaXguMTkiLCJpZGVWZXJzaW9uIjoiIn0="
	parts := strings.SplitN(strings.TrimPrefix(bearer, "Bearer COSY."), ".", 3)
	if len(parts) != 2 {
		t.Fatalf("bearer = %q, want two dot-separated parts", bearer)
	}
	if parts[0] != goldenB64 {
		t.Fatalf("identity part = %s, want the WASM golden %s", parts[0], goldenB64)
	}
	if parts[1] != "61e82033157daeaab04685f056f27eb1" {
		t.Fatalf("signature = %s, want the WASM golden", parts[1])
	}

	// GET vector: empty encoded body, model-list path.
	bearerGet := SignCosyBearer(requestID, "INFO_VAL", "KEY_VAL", "1700000000", "", "/api/v2/model/list")
	if !strings.HasPrefix(bearerGet, "Bearer COSY."+goldenB64+".") {
		t.Fatalf("GET bearer = %q", bearerGet)
	}
	if got := strings.TrimPrefix(bearerGet, "Bearer COSY."+goldenB64+"."); got == "" || len(got) != 32 {
		t.Fatalf("GET signature = %q, want a 32-hex md5", got)
	}
}

// signPreimageMD5 recomputes the signature the way the WASM does, so a bearer
// built by PrepareRequestHeaders can be verified end to end.
func signPreimageMD5(b64Part, cosyKey, cosyDate, encodedBody, signPath string) string {
	preimage := b64Part + "\n" + cosyKey + "\n" + cosyDate + "\n" + encodedBody + "\n" + signPath
	sum := md5.Sum([]byte(preimage))
	return hex.EncodeToString(sum[:])
}

// --- the sign-in surface ----------------------------------------------------

// The capabilities the subscription declares at compile time: a method
// signature drifting from the surfaces' interfaces fails the build here too.
var (
	_ subscription.UsageReader   = qoqoSubscription{}
	_ subscription.AccountReader = qoqoSubscription{}
	_ subscription.LogoutRemover = qoqoSubscription{}
)

func TestThePluginRegistersItself(t *testing.T) {
	if !llm.HasProviderFactory("qoqo") {
		t.Fatal("the qoqo provider factory is not registered")
	}
}

func TestProbeIsLocalOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QOQO_STATE", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the probe called the gateway: %s", r.URL.Path)
	}))
	defer server.Close()
	previous := GatewayBaseURL
	t.Cleanup(func() { GatewayBaseURL = previous })
	GatewayBaseURL = server.URL

	sub := qoqoSubscription{}
	if check := sub.Probe(context.Background(), subscription.Env{Home: home}); check.State != turn.SignInMissing {
		t.Fatalf("probe state = %v, want SignInMissing", check.State)
	}
	storedSignIn(t, nil, home)
	if check := sub.Probe(context.Background(), subscription.Env{Home: home}); check.State != turn.SignInUsable {
		t.Fatalf("probe state = %v, want SignInUsable", check.State)
	}
}

func TestAccountNamesThePool(t *testing.T) {
	home := t.TempDir()
	sub := qoqoSubscription{}
	if _, ok, err := sub.Account(context.Background(), subscription.Env{Home: home}); err != nil || ok {
		t.Fatalf("Account before sign-in = ok:%v err:%v, want not found", ok, err)
	}
	storedSignIn(t, nil, home)
	account, ok, err := sub.Account(context.Background(), subscription.Env{Home: home})
	if err != nil || !ok {
		t.Fatalf("Account: %v (ok=%v)", err, ok)
	}
	if account.Name != "QoQo 号池" {
		t.Fatalf("account name = %q", account.Name)
	}
	if account.Detail != "" || !account.PlanExpiresAt.IsZero() {
		t.Fatalf("account detail = %q plan = %v, want empty", account.Detail, account.PlanExpiresAt)
	}
}

func TestLogoutClearsTheSignInAndAnswersTheExternalSource(t *testing.T) {
	ctx := context.Background()
	sub := qoqoSubscription{}

	t.Run("with a local install", func(t *testing.T) {
		home := t.TempDir()
		db := testState(t)
		storedSignIn(t, db, home)
		writeQoQoConfig(t, "127.0.0.1", 0, true, false)
		err := sub.Logout(ctx, subscription.Env{Home: home, DB: db})
		if !errors.Is(err, subscription.ErrExternalLogin) {
			t.Fatalf("logout error = %v, want ErrExternalLogin", err)
		}
		if _, ok, err := loadSignIn(ctx, db, home); err != nil || ok {
			t.Fatalf("the sign-in survived the logout (ok=%v, err=%v)", ok, err)
		}
		if _, err := os.Stat(signInPath(home)); !os.IsNotExist(err) {
			t.Fatal("the sign-in file survived the logout")
		}
	})

	t.Run("without a local install", func(t *testing.T) {
		home := t.TempDir()
		db := testState(t)
		t.Setenv("QOQO_STATE", t.TempDir())
		storedSignIn(t, db, home)
		if err := sub.Logout(ctx, subscription.Env{Home: home, DB: db}); err != nil {
			t.Fatalf("logout error = %v, want nil", err)
		}
		if _, ok, err := loadSignIn(ctx, db, home); err != nil || ok {
			t.Fatalf("the sign-in survived the logout (ok=%v, err=%v)", ok, err)
		}
	})
}

func TestStartImportsAndWaitAnswers(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port
	writeQoQoConfig(t, "127.0.0.1", port, true, false)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sash/api/v2/me/usage" {
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"qoderUsage":{}}`))
	}))

	home := t.TempDir()
	db := testState(t)
	sub := qoqoSubscription{}
	login, err := sub.Start(ctx, subscription.Env{Home: home, DB: db}, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if login.AuthorizeURL() != "" || login.UserCode() != "" {
		t.Fatal("this sign-in has no address and no code")
	}
	if err := login.Submit(ctx, "anything"); err == nil {
		t.Fatal("this sign-in takes nothing to paste")
	}
	if err := login.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	signIn, ok, err := loadSignIn(ctx, db, home)
	if err != nil || !ok {
		t.Fatalf("load the sign-in: %v (ok=%v)", err, ok)
	}
	wantProxy := "http://127.0.0.1:" + strconv.Itoa(port)
	if signIn.ProxyURL != wantProxy {
		t.Fatalf("proxy = %q, want %q", signIn.ProxyURL, wantProxy)
	}
	if signIn.ObtainedAt.IsZero() {
		t.Fatal("the sign-in carries no obtained_at")
	}
}

func TestOffersCarryThePoolEndpoint(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	sub := qoqoSubscription{}

	t.Run("static fallback without a sign-in", func(t *testing.T) {
		t.Setenv("QOQO_STATE", t.TempDir())
		home := t.TempDir()
		db := testState(t)
		offers, err := sub.Offers(ctx, subscription.Env{Home: home, DB: db})
		if err != nil {
			t.Fatalf("Offers: %v", err)
		}
		if len(offers) != len(staticQoQoModels()) {
			t.Fatalf("offers = %d, want %d", len(offers), len(staticQoQoModels()))
		}
		byModel := make(map[string]subscription.Offer, len(offers))
		for _, offer := range offers {
			if offer.Subscription != "qoqo" || offer.Provider != "qoqo" {
				t.Fatalf("offer identity = %+v", offer)
			}
			if offer.BaseURL != InferBaseURL {
				t.Fatalf("%s base = %q, want %q", offer.Model, offer.BaseURL, InferBaseURL)
			}
			if offer.APIPath != "/algo/api/v2/service/pro/sse/agent_chat_generation" {
				t.Fatalf("%s path = %q", offer.Model, offer.APIPath)
			}
			if offer.Name == "" {
				t.Fatalf("%s carries no display name", offer.Model)
			}
			byModel[offer.Model] = offer
		}
		auto, ok := byModel["auto"]
		if !ok {
			t.Fatal("auto is not offered")
		}
		if auto.Name != "Auto" || auto.ContextWindow != 1_000_000 || !auto.Default {
			t.Fatalf("auto offer = %+v", auto)
		}
		if auto.Efforts != nil || auto.ReasoningOff == nil || *auto.ReasoningOff {
			t.Fatalf("auto thinking = %v off=%v", auto.Efforts, auto.ReasoningOff)
		}
		if auto.Modalities[llm.ModalityImage] != true {
			t.Fatalf("auto modalities = %+v", auto.Modalities)
		}
		ultimate, ok := byModel["ultimate"]
		if !ok {
			t.Fatal("ultimate is not offered")
		}
		if got := strings.Join(ultimate.Efforts, ","); got != "low,medium,high,xhigh,max" {
			t.Fatalf("ultimate efforts = %q", got)
		}
		if ultimate.DefaultEffort != "high" || ultimate.ReasoningOff == nil || *ultimate.ReasoningOff {
			t.Fatalf("ultimate thinking = %+v", ultimate)
		}
		if !ultimate.Default || ultimate.Modalities[llm.ModalityImage] != true {
			t.Fatalf("ultimate flags = %+v", ultimate)
		}
		latest, ok := byModel["qmodel_latest"]
		if !ok {
			t.Fatal("qmodel_latest is not offered")
		}
		if latest.Name != "Qwen4-Max" || !latest.Default || latest.DefaultEffort != "high" {
			t.Fatalf("qmodel_latest offer = %+v", latest)
		}
		if got := strings.Join(latest.Efforts, ","); got != "low,high,xhigh" {
			t.Fatalf("qmodel_latest efforts = %q", got)
		}
		if fast, ok := byModel["fast"]; !ok || fast.Default || fast.Efforts != nil {
			t.Fatalf("fast offer = %+v ok=%v", fast, ok)
		}
	})

	t.Run("live listing through the proxy", func(t *testing.T) {
		home := t.TempDir()
		storedSignIn(t, nil, home)
		server := withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/algo/api/v2/model/list" {
				t.Errorf("unexpected %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.URL.Query().Get("Encode") != "1" {
				t.Error("the listing must ask Encode=1")
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer COSY.") {
				t.Error("the listing must carry the COSY bearer")
			}
			records := []qoderModelRecord{{
				Key: "pool-model", DisplayName: "Pool Model", MaxInputTokens: 128000, IsVL: true,
				Contexts: productionContextTiers, Thinking: thinking(true, "high", "low", "high"),
			}}
			raw, err := json.Marshal(map[string]any{"app": records})
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = w.Write([]byte(EncodePayload(raw)))
		}))
		offers, err := sub.Offers(ctx, subscription.Env{Home: home})
		if err != nil {
			t.Fatalf("Offers: %v", err)
		}
		if len(offers) != 1 {
			t.Fatalf("offers = %+v, want the live record only", offers)
		}
		offer := offers[0]
		if offer.Model != "pool-model" || offer.Name != "Pool Model" {
			t.Fatalf("offer = %+v", offer)
		}
		if offer.BaseURL != server.URL || offer.APIPath != "/algo/api/v2/service/pro/sse/agent_chat_generation" {
			t.Fatalf("offer endpoint = %+v", offer)
		}
		if offer.ContextWindow != 1_000_000 {
			t.Fatalf("offer window = %d, want the top context tier", offer.ContextWindow)
		}
		if got := strings.Join(offer.Efforts, ","); got != "low,high" {
			t.Fatalf("offer efforts = %q", got)
		}
		if offer.DefaultEffort != "high" || offer.ReasoningOff == nil || !*offer.ReasoningOff {
			t.Fatalf("offer thinking = %+v", offer)
		}
		if offer.Default || offer.Modalities[llm.ModalityImage] != true {
			t.Fatalf("offer flags = %+v", offer)
		}
	})
}

func TestRefreshKeyHasNothingToRefresh(t *testing.T) {
	if err := (qoqoSubscription{}).RefreshKey(context.Background(), subscription.Env{}, "row"); !errors.Is(err, subscription.ErrNoKeyToRefresh) {
		t.Fatalf("RefreshKey error = %v, want ErrNoKeyToRefresh", err)
	}
}

func TestProvisionWritesOneRowPerOffer(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	offers := []subscription.Offer{
		{Subscription: "qoqo", Provider: "qoqo", Model: "auto", Name: "Auto", BaseURL: GatewayBaseURL, APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation", ContextWindow: 1_000_000},
		{Subscription: "qoqo", Provider: "qoqo", Model: "ultimate", Name: "Ultimate", BaseURL: GatewayBaseURL, APIPath: "/algo/api/v2/service/pro/sse/agent_chat_generation", ContextWindow: 1_000_000},
	}
	ids, err := (qoqoSubscription{}).Provision(context.Background(), subscription.Env{Home: home, DB: db}, offers, subscription.ProvisionOptions{})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if len(ids) != len(offers) {
		t.Fatalf("rows = %d, want %d", len(ids), len(offers))
	}
}

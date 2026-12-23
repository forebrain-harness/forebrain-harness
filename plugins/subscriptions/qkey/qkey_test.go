// qkey_test.go pins the plugin against the relay contract: the golden
// signatures the reviewer computed with QKey's own algorithm, the dispatch
// of every platform's sealed reference, and the surface every sign-in is
// driven through.
//
// Nothing here reads the owner's QKey install, the login keychain or a real
// credential: every path is driven with synthetic references and a local
// server.
package qkey

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// --- the golden signature vectors -----------------------------------------

// The inputs the reviewer computed the expected hexes with.
const (
	goldenDevice    = "TESTDEVICE-0001"
	goldenCode      = "QD-TEST-CODE-000001"
	goldenToken     = "test-client-token-0123456789"
	goldenTS        = "1700000000"
	goldenNonce     = "0123456789abcdef0123456789abcdef"
	goldenCatalogID = "catalog-0123456789abcdef0123456789abcdef"
	goldenCallID    = "qk-call-0123456789abcdef0123456789abcdef"
)

func TestSignatureGoldenVectors(t *testing.T) {
	cases := []struct {
		name string
		call relayCall
		want string
	}{
		{
			name: "the catalogue request",
			call: relayCall{
				device: goldenDevice, code: goldenCode, model: "",
				action: relayActionModels, requestID: goldenCatalogID,
				body: []byte("{}"), clientToken: goldenToken,
				ts: goldenTS, nonce: goldenNonce,
			},
			want: "00b3194fbe1eba10b06a0cf1e28a59240ed6b17255e2a2d142d6bea00debd3de",
		},
		{
			name: "the chat request",
			call: relayCall{
				device: goldenDevice, code: goldenCode, model: "deepseek-v4-pro",
				action: relayActionChat, requestID: goldenCallID,
				body:        []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":16}`),
				clientToken: goldenToken,
				ts:          goldenTS, nonce: goldenNonce,
			},
			want: "7c98107407a8eb487684e6d5d64490fc0b0ecd617948047d748ee280233825c7",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header, err := tc.call.headers()
			if err != nil {
				t.Fatalf("headers: %v", err)
			}
			if got := header.Get("X-QKey-Signature"); got != tc.want {
				t.Fatalf("X-QKey-Signature = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSignatureCoversTheBytesOnTheWire(t *testing.T) {
	call := relayCall{
		device: goldenDevice, code: goldenCode, model: "deepseek-v4-pro",
		action: relayActionChat, requestID: goldenCallID,
		body: []byte(`{"model":"deepseek-v4-pro"}`), clientToken: goldenToken,
		ts: goldenTS, nonce: goldenNonce,
	}
	first, err := call.headers()
	if err != nil {
		t.Fatalf("headers: %v", err)
	}
	call.body = []byte(`{"model":"deepseek-v4-pro" }`)
	second, err := call.headers()
	if err != nil {
		t.Fatalf("headers: %v", err)
	}
	if first.Get("X-QKey-Signature") == second.Get("X-QKey-Signature") {
		t.Fatal("one flipped body byte left the signature unchanged")
	}
}

func TestNormalizeCode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"QD-TEST-CODE-000001", "QDTESTCODE000001"},
		{"qd-test-code-000001", "QDTESTCODE000001"},
		{"qd test code 000001", "QDTESTCODE000001"},
		{"QD-TEST-CODE-000001-中文", "QDTESTCODE000001"},
	}
	for _, tc := range cases {
		got, err := normalizeCode(tc.in)
		if err != nil {
			t.Fatalf("normalizeCode(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("normalizeCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := normalizeCode("---"); err == nil {
		t.Fatal("a code with no letters or digits must fail")
	}
}

func TestRelayHeadersCarryTheRequestIdNotTheAction(t *testing.T) {
	call := relayCall{
		device: goldenDevice, code: goldenCode, model: "deepseek-v4-pro",
		action: relayActionChat, requestID: goldenCallID,
		body: []byte(`{"model":"deepseek-v4-pro"}`), clientToken: goldenToken,
		ts: goldenTS, nonce: goldenNonce,
	}
	header, err := call.headers()
	if err != nil {
		t.Fatalf("headers: %v", err)
	}
	if got := header.Get("X-QKey-Call"); got != goldenCallID {
		t.Fatalf("X-QKey-Call = %q, want the request id %q", got, goldenCallID)
	}
	if got := header.Get("X-QKey-Call"); got == call.action {
		t.Fatal("X-QKey-Call carries the action")
	}
	if got := header.Get("X-QKey-Model"); got != "deepseek-v4-pro" {
		t.Fatalf("X-QKey-Model = %q", got)
	}
	if got := header.Get("X-Client-Request-Id"); got != header.Get("X-QKey-Call") {
		t.Fatal("X-Client-Request-Id and X-QKey-Call must be the same value")
	}
	if got := header.Get("X-QKey-Code"); got != goldenCode {
		t.Fatalf("X-QKey-Code = %q, want the full card number", got)
	}
	if got := header.Get("Authorization"); got != "Bearer qkey-device-auth" {
		t.Fatalf("Authorization = %q", got)
	}
	for name, values := range header {
		for _, value := range values {
			if strings.Contains(value, goldenToken) {
				t.Fatalf("header %s carries the credential", name)
			}
		}
	}
}

func TestPlatformIdentity(t *testing.T) {
	platform := relayPlatform()
	agent := relayUserAgent()
	switch runtime.GOOS {
	case "darwin":
		if platform == "" {
			t.Fatal("a macOS client sends the platform header")
		}
		if !strings.Contains(agent, "(macOS)") {
			t.Fatalf("User-Agent = %q", agent)
		}
	case "linux":
		if platform != "" {
			t.Fatalf("a Linux client sends no platform header, got %q", platform)
		}
		if !strings.Contains(agent, "(Linux)") {
			t.Fatalf("User-Agent = %q", agent)
		}
	case "windows":
		if platform != "" {
			t.Fatalf("a Windows client sends no platform header, got %q", platform)
		}
		if agent != "" {
			t.Fatalf("a Windows client sends no User-Agent, got %q", agent)
		}
	}
}

// --- the credential --------------------------------------------------------

func TestStateDirResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	cases := []struct {
		goos string
		want string
	}{
		{"darwin", filepath.Join(home, "Library", "Application Support", "QKey", "state")},
		{"windows", filepath.Join(home, "AppData", "Local", "QKey", "state")},
		{"linux", filepath.Join(home, ".local", "share", "QKey", "state")},
	}
	for _, tc := range cases {
		got, err := defaultStateDir(tc.goos)
		if err != nil {
			t.Fatalf("defaultStateDir(%q): %v", tc.goos, err)
		}
		if got != tc.want {
			t.Fatalf("defaultStateDir(%q) = %q, want %q", tc.goos, got, tc.want)
		}
	}
	// The environment overrides come first, and the first one wins.
	t.Setenv("QODR_STATE", filepath.Join(home, "from-qodr"))
	t.Setenv("QKEY_STATE", filepath.Join(home, "from-qkey"))
	got, err := stateDir()
	if err != nil {
		t.Fatalf("stateDir: %v", err)
	}
	if want := filepath.Join(home, "from-qodr"); got != want {
		t.Fatalf("stateDir() = %q, want %q", got, want)
	}
	t.Setenv("QODR_STATE", "")
	got, err = stateDir()
	if err != nil {
		t.Fatalf("stateDir: %v", err)
	}
	if want := filepath.Join(home, "from-qkey"); got != want {
		t.Fatalf("stateDir() = %q, want %q", got, want)
	}
}

// writeQKeyInstall writes a QKey install's state files: the device identity
// and the redeem list, whose client token is a sealed reference.
func writeQKeyInstall(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("state dir: %v", err)
	}
	identity := `{"version":1,"machine_code":"TESTDEVICE-0001"}`
	if err := os.WriteFile(filepath.Join(dir, "device-identity.json"), []byte(identity), 0o600); err != nil {
		t.Fatalf("device identity: %v", err)
	}
	redeems := `{"user_id":"TESTDEVICE-0001","codes":[{"code":"QD-TEST-CODE-000001","client_token":"mac-keychain-v2:` + strings.Repeat("a", 64) + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, "redeems.json"), []byte(redeems), 0o600); err != nil {
		t.Fatalf("redeems: %v", err)
	}
}

func TestImportLocalReadsTheSealedReference(t *testing.T) {
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	var seen sealedRef
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		seen = ref
		return "plain-token", nil
	}
	credential, err := importLocal(context.Background())
	if err != nil {
		t.Fatalf("importLocal: %v", err)
	}
	if credential.Device != "TESTDEVICE-0001" {
		t.Fatalf("device = %q", credential.Device)
	}
	if credential.UserID != "TESTDEVICE-0001" {
		t.Fatalf("user id = %q", credential.UserID)
	}
	if len(credential.Codes) != 1 || credential.Codes[0] != "QD-TEST-CODE-000001" {
		t.Fatalf("codes = %v", credential.Codes)
	}
	if credential.Tokens["QD-TEST-CODE-000001"] != "plain-token" {
		t.Fatal("the sealed reference was not revealed into the token")
	}
	if seen.store != storeKeychain || seen.payload != strings.Repeat("a", 64) {
		t.Fatalf("the reference was not parsed as a keychain reference: %+v", seen)
	}
}

func TestImportLocalWithoutAnInstallIsTyped(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QODR_STATE", dir)
	if _, err := importLocal(context.Background()); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("importLocal error = %v, want ErrNoLocalInstall", err)
	}
	// A redeem list without a device identity is the same answer.
	writeQKeyInstall(t, dir)
	if err := os.Remove(filepath.Join(dir, "device-identity.json")); err != nil {
		t.Fatalf("remove the device identity: %v", err)
	}
	if _, err := importLocal(context.Background()); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("importLocal error = %v, want ErrNoLocalInstall", err)
	}
}

func TestRevealTokenRoutesEveryPlatformReference(t *testing.T) {
	cases := []struct {
		name      string
		reference string
		store     string
		payload   string
	}{
		{
			name:      "the macOS login keychain",
			reference: "mac-keychain-v2:" + strings.Repeat("a", 64),
			store:     storeKeychain,
			payload:   strings.Repeat("a", 64),
		},
		{
			name:      "the Windows DPAPI store",
			reference: "dpapi:" + strings.Repeat("Q", 43) + "==",
			store:     storeDPAPI,
			payload:   strings.Repeat("Q", 43) + "==",
		},
		{
			name:      "the Linux Secret Service",
			reference: "secret-service:" + strings.Repeat("b", 64),
			store:     storeSecretService,
			payload:   strings.Repeat("b", 64),
		},
	}
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen sealedRef
			readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
				seen = ref
				return "plain-token", nil
			}
			token, err := revealToken(context.Background(), tc.reference)
			if err != nil {
				t.Fatalf("revealToken: %v", err)
			}
			if token != "plain-token" {
				t.Fatalf("token = %q", token)
			}
			if seen.store != tc.store || seen.payload != tc.payload {
				t.Fatalf("the reference reached %+v, want store %q payload %q", seen, tc.store, tc.payload)
			}
		})
	}
}

func TestRevealTokenRejectsTheFormatsItCannotRead(t *testing.T) {
	for _, reference := range []string{
		"",
		"mac-keychain:0123",
		"some-other-store:0123",
	} {
		if _, err := revealToken(context.Background(), reference); !errors.Is(err, ErrCredentialUnreadable) {
			t.Fatalf("revealToken(%q) error = %v, want ErrCredentialUnreadable", reference, err)
		}
	}
}

func TestEveryPlatformHasAStore(t *testing.T) {
	// Whatever this build is, a reference it cannot read must answer with
	// the typed error — never with a silent skip or a panic.
	for _, ref := range []sealedRef{
		{store: storeKeychain, payload: "x"},
		{store: storeDPAPI, payload: "eA=="},
		{store: storeSecretService, payload: "x"},
	} {
		token, err := platformSecret(context.Background(), ref)
		if err == nil && token == "" {
			t.Fatalf("the %s store answered nothing and no error", ref.store)
		}
		if err != nil && !errors.Is(err, ErrCredentialUnreadable) {
			t.Fatalf("the %s store answered %v, want a typed error", ref.store, err)
		}
	}
}

func TestNoRedeemCall(t *testing.T) {
	// The needle is built at run time so that this file does not hold the
	// endpoint it forbids.
	needle := "api/" + "redeem"
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(raw), needle) {
			t.Fatalf("%s calls the card server's redeem endpoint", name)
		}
	}
}

// --- the transport ---------------------------------------------------------

// testCredential writes a stored credential into a Forebrain home.
func testCredential(t *testing.T, home string) Credential {
	t.Helper()
	credential := Credential{
		Server:     relayServer,
		Device:     goldenDevice,
		UserID:     goldenDevice,
		Codes:      []string{goldenCode},
		Tokens:     map[string]string{goldenCode: goldenToken},
		ObtainedAt: time.Now(),
	}
	if err := saveCredential(context.Background(), nil, home, credential); err != nil {
		t.Fatalf("save the credential: %v", err)
	}
	return credential
}

func TestTransportSignsTheBytesItSends(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	body := []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}]}`)
	var seen http.Header
	var seenBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		seenBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1"}`))
	}))
	defer server.Close()

	transport := &Transport{Home: home}
	req := httptest.NewRequest(http.MethodPost, server.URL+relayBasePath+"/chat/completions", bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !bytes.Equal(seenBody, body) {
		t.Fatalf("the body on the wire = %q, want %q", seenBody, body)
	}
	if seen.Get("X-QKey-Call") == "" || seen.Get("X-QKey-Call") == relayActionChat {
		t.Fatalf("X-QKey-Call = %q", seen.Get("X-QKey-Call"))
	}
	if seen.Get("X-QKey-Model") != "deepseek-v4-pro" {
		t.Fatalf("X-QKey-Model = %q", seen.Get("X-QKey-Model"))
	}
	if seen.Get("X-QKey-Signature") == "" {
		t.Fatal("the request carries no signature")
	}
	if seen.Get("X-QKey-Device") != goldenDevice {
		t.Fatalf("X-QKey-Device = %q", seen.Get("X-QKey-Device"))
	}
	for name, values := range seen {
		for _, value := range values {
			if strings.Contains(value, goldenToken) {
				t.Fatalf("header %s carries the credential", name)
			}
		}
	}
}

func TestTransportHonoursTheClientsOwnChain(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	var called bool
	transport := &Transport{Home: home}
	transport.SetBase(roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("{}")),
			Header:     http.Header{},
			Request:    req,
		}, nil
	}))
	req := httptest.NewRequest(http.MethodPost, "https://qkey.example/api/relay/chat/completions",
		strings.NewReader(`{"model":"fast"}`))
	if _, err := transport.RoundTrip(req); err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	if !called {
		t.Fatal("the client's own chain was not used")
	}
}

// roundTripperFunc is a RoundTripper a test can stand in for.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTransportMapsARefusalToTheRelayWording(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"credits_exhausted","message":"secret upstream detail"}}`))
	}))
	defer server.Close()
	transport := &Transport{Home: home}
	req := httptest.NewRequest(http.MethodPost, server.URL+relayBasePath+"/chat/completions",
		strings.NewReader(`{"model":"fast"}`))
	_, err := transport.RoundTrip(req)
	if err == nil {
		t.Fatal("a refused request must fail")
	}
	if !strings.Contains(err.Error(), "余额不足") {
		t.Fatalf("error = %v, want the relay's own wording", err)
	}
	if strings.Contains(err.Error(), "secret upstream detail") {
		t.Fatalf("the raw upstream body reached the error: %v", err)
	}
}

func TestTransportRetriesOnceAfterACredentialRefusal(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return "rotated-token", nil
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		// The relay accepts only a request signed with the rotated token.
		if !signedWithToken(r, body, "rotated-token", relayActionChat, "fast") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"code_invalid","message":"兑换码已失效"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1"}`))
	}))
	defer server.Close()
	transport := &Transport{Home: home}
	req := httptest.NewRequest(http.MethodPost, server.URL+relayBasePath+"/chat/completions",
		strings.NewReader(`{"model":"fast"}`))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if calls != 2 {
		t.Fatalf("the relay was asked %d times, want 2", calls)
	}
	// The rotated token is the one the retry signed with.
	stored, ok, err := loadCredential(context.Background(), nil, home)
	if err != nil || !ok {
		t.Fatalf("load the credential: %v", err)
	}
	if stored.Tokens[goldenCode] != "rotated-token" {
		t.Fatal("the rotated token was not stored")
	}
}

func TestTransportGivesUpAfterOneRetry(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return "rotated-token", nil
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"code_invalid"}}`))
	}))
	defer server.Close()
	transport := &Transport{Home: home}
	req := httptest.NewRequest(http.MethodPost, server.URL+relayBasePath+"/chat/completions",
		strings.NewReader(`{"model":"fast"}`))
	_, err := transport.RoundTrip(req)
	if err == nil {
		t.Fatal("a refused request must fail")
	}
	if !errors.Is(err, ErrCredentialExpired) {
		t.Fatalf("error = %v, want the credential error", err)
	}
	if calls != 2 {
		t.Fatalf("the relay was asked %d times, want 2", calls)
	}
}

// --- the catalogue ---------------------------------------------------------

func TestFetchCatalogAsksTheRelay(t *testing.T) {
	home := t.TempDir()
	credential := testCredential(t, home)
	var seen http.Header
	var seenBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		seenBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fast","object":"model"}]}`))
	}))
	defer server.Close()
	previous := relayBase
	t.Cleanup(func() { relayBase = previous })
	relayBase = server.URL

	ids, err := fetchCatalog(context.Background(), credential, func(ctx context.Context) (Credential, error) {
		return credential, nil
	})
	if err != nil {
		t.Fatalf("fetchCatalog: %v", err)
	}
	if len(ids) != 1 || ids[0] != "fast" {
		t.Fatalf("ids = %v", ids)
	}
	if string(seenBody) != "{}" {
		t.Fatalf("the catalogue body = %q, want the empty object", seenBody)
	}
	if seen.Get("X-QKey-Call") == "" || !strings.HasPrefix(seen.Get("X-QKey-Call"), relayCatalogPrefix) {
		t.Fatalf("X-QKey-Call = %q, want a catalogue request id", seen.Get("X-QKey-Call"))
	}
	if seen.Get("X-QKey-Model") != "" {
		t.Fatalf("X-QKey-Model = %q, want none for the catalogue", seen.Get("X-QKey-Model"))
	}
}

// TestFetchCatalogRetrySignsWithTheRefreshedCredential proves the retry
// after a refusal carries the credential that was read out of QKey's store
// again: the relay here accepts a request only when its signature matches
// the refreshed token, so a retry signed with the stale one is refused.
func TestFetchCatalogRetrySignsWithTheRefreshedCredential(t *testing.T) {
	home := t.TempDir()
	credential := testCredential(t, home)
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	const rotated = "rotated-client-token"
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return rotated, nil
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if !signedWithToken(r, body, rotated, relayActionModels, "") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"network_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fast","object":"model"}]}`))
	}))
	defer server.Close()
	previousBase := relayBase
	t.Cleanup(func() { relayBase = previousBase })
	relayBase = server.URL

	ids, err := fetchCatalog(context.Background(), credential, func(ctx context.Context) (Credential, error) {
		return refreshCredential(ctx, subscription.Env{Home: home})
	})
	if err != nil {
		t.Fatalf("fetchCatalog: %v", err)
	}
	if len(ids) != 1 || ids[0] != "fast" {
		t.Fatalf("ids = %v", ids)
	}
	if calls != 2 {
		t.Fatalf("the relay was asked %d times, want 2", calls)
	}
}

// signedWithToken reports whether the request carries the signature the
// relay computes for the given token.
func signedWithToken(r *http.Request, body []byte, token, action, model string) bool {
	normalized, err := normalizeCode(r.Header.Get("X-QKey-Code"))
	if err != nil {
		return false
	}
	preimage := relayPreimage(action, r.Header.Get("X-QKey-Device"), normalized,
		model, r.Header.Get("X-QKey-Call"), body,
		r.Header.Get("X-QKey-Ts"), r.Header.Get("X-QKey-Nonce"))
	return r.Header.Get("X-QKey-Signature") == relaySignature(token, preimage)
}

func TestFetchCatalogReportsARefusedCredential(t *testing.T) {
	home := t.TempDir()
	credential := testCredential(t, home)
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return "rotated-token", nil
	}
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"network_error"}}`))
	}))
	defer server.Close()
	previousBase := relayBase
	t.Cleanup(func() { relayBase = previousBase })
	relayBase = server.URL

	_, err := fetchCatalog(context.Background(), credential, func(ctx context.Context) (Credential, error) {
		return refreshCredential(ctx, subscription.Env{Home: home})
	})
	if !errors.Is(err, ErrCredentialExpired) {
		t.Fatalf("error = %v, want the credential error", err)
	}
	if calls != 2 {
		t.Fatalf("the relay was asked %d times, want 2", calls)
	}
}

func TestParseCatalog(t *testing.T) {
	ids, err := parseCatalog([]byte(`{"object":"list","data":[{"id":"fast","object":"model"},{"id":"deepseek-v4-pro","object":"model"}]}`))
	if err != nil {
		t.Fatalf("parseCatalog: %v", err)
	}
	if len(ids) != 2 || ids[0] != "fast" || ids[1] != "deepseek-v4-pro" {
		t.Fatalf("ids = %v", ids)
	}
	if _, err := parseCatalog([]byte(`{"object":"list","data":[]}`)); err == nil {
		t.Fatal("an empty catalogue must fail")
	}
	if _, err := parseCatalog([]byte(`not json`)); err == nil {
		t.Fatal("a broken catalogue must fail")
	}
}

func TestOffersCarryTheRelayIdsVerbatim(t *testing.T) {
	offers := offersFromCatalog([]string{"fast", "deepseek-v4-pro"})
	if len(offers) != 2 {
		t.Fatalf("offers = %d", len(offers))
	}
	for i, offer := range offers {
		if offer.Model != []string{"fast", "deepseek-v4-pro"}[i] {
			t.Fatalf("offer %d model = %q", i, offer.Model)
		}
		if offer.Provider != "qkey" || offer.Subscription != "qkey" {
			t.Fatalf("offer %d = %+v", i, offer)
		}
		if offer.BaseURL != relayBaseURL || offer.APIPath != "/chat/completions" {
			t.Fatalf("offer %d endpoint = %+v", i, offer)
		}
		if offer.ContextWindow != 0 || len(offer.Modalities) != 0 || offer.Efforts != nil ||
			offer.DefaultEffort != "" || offer.ReasoningOff != nil {
			t.Fatalf("offer %d claims capabilities the listing never stated: %+v", i, offer)
		}
	}
}

// --- the Secret Service's wire format --------------------------------------

func TestDBusAlignment(t *testing.T) {
	cases := []struct {
		signature string
		want      int
	}{
		{"y", 1}, {"b", 1}, {"g", 1}, {"v", 1}, {"h", 1},
		{"n", 2}, {"q", 2},
		{"i", 4}, {"u", 4}, {"s", 4}, {"o", 4},
		{"x", 8}, {"t", 8}, {"d", 8},
		{"(yv)", 8}, {"{sv}", 8},
		{"a{ss}", 4}, {"ay", 4}, {"a{sv}", 4},
	}
	for _, tc := range cases {
		if got := dbusAlignment(tc.signature); got != tc.want {
			t.Fatalf("dbusAlignment(%q) = %d, want %d", tc.signature, got, tc.want)
		}
	}
}

func TestSplitDbusTypes(t *testing.T) {
	cases := []struct {
		signature string
		want      []string
	}{
		{"oayays", []string{"o", "ay", "ay", "s"}},
		{"sv", []string{"s", "v"}},
		{"a{sv}", []string{"a{sv}"}},
		{"a{ss}", []string{"a{ss}"}},
		{"(yv)", []string{"(yv)"}},
		{"aay", []string{"aay"}},
		{"", nil},
	}
	for _, tc := range cases {
		got := splitDbusTypes(tc.signature)
		if len(got) != len(tc.want) {
			t.Fatalf("splitDbusTypes(%q) = %v, want %v", tc.signature, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("splitDbusTypes(%q) = %v, want %v", tc.signature, got, tc.want)
			}
		}
	}
}

func TestEndOfBracketed(t *testing.T) {
	cases := []struct {
		signature string
		index     int
		want      int
	}{
		{"(yv)", 0, 4},
		{"{sv}", 0, 4},
		{"a{sv}", 1, 5},
		{"(a{sv})", 0, 7},
		{"(unclosed", 0, 9},
	}
	for _, tc := range cases {
		if got := endOfBracketed(tc.signature, tc.index); got != tc.want {
			t.Fatalf("endOfBracketed(%q, %d) = %d, want %d", tc.signature, tc.index, got, tc.want)
		}
	}
}

func TestParseObjectPaths(t *testing.T) {
	// A hand-written "ao" reply: two object paths, the second one padded to
	// its own four-byte alignment.
	raw := []byte{
		0x0F, 0x00, 0x00, 0x00, // the array's byte length: 15
		0x02, 0x00, 0x00, 0x00, '/', 'a', 0x00, // "/a"
		0x00,                                   // padding to the next path's alignment
		0x02, 0x00, 0x00, 0x00, '/', 'b', 0x00, // "/b"
	}
	paths, err := parseObjectPaths(raw)
	if err != nil {
		t.Fatalf("parseObjectPaths: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/a" || paths[1] != "/b" {
		t.Fatalf("paths = %v", paths)
	}
	if _, err := parseObjectPaths([]byte{0x08, 0x00, 0x00, 0x00, 0x01}); err == nil {
		t.Fatal("a truncated answer must fail")
	}
}

func TestParseGetSecret(t *testing.T) {
	// A hand-written "(oayays)" reply: the session path, an empty parameter
	// array, the credential and the content type.
	raw := []byte{
		0x02, 0x00, 0x00, 0x00, '/', 's', 0x00, // the session path "/s"
		0x00,                   // padding to the array's alignment
		0x00, 0x00, 0x00, 0x00, // the parameters array, empty
		0x03, 0x00, 0x00, 0x00, 'a', 'b', 'c', // the credential "abc"
		0x0A, 0x00, 0x00, 0x00, 't', 'e', 'x', 't', '/', 'p', 'l', 'a', 'i', 'n', 0x00, // "text/plain"
	}
	secret, err := parseGetSecret(raw)
	if err != nil {
		t.Fatalf("parseGetSecret: %v", err)
	}
	if string(secret) != "abc" {
		t.Fatalf("secret = %q, want %q", secret, "abc")
	}
}

func TestParseOpenSession(t *testing.T) {
	// A hand-written "ov" reply: the unlock path, then the result variant
	// that holds the session.
	raw := []byte{
		0x01, 0x00, 0x00, 0x00, '/', 0x00, // the unlock path "/"
		0x01, 'o', 0x00, // the result variant's type
		0x00, 0x00, 0x00, // padding to the path's alignment
		0x04, 0x00, 0x00, 0x00, '/', 'a', 'b', 'c', 0x00, // the session path "/abc"
	}
	session, err := parseOpenSession(raw)
	if err != nil {
		t.Fatalf("parseOpenSession: %v", err)
	}
	if session != "/abc" {
		t.Fatalf("session = %q", session)
	}
	if _, err := parseOpenSession([]byte{0x01, 0x00, 0x00, 0x00, '/', 0x00, 0x01, 's', 0x00}); err == nil {
		t.Fatal("a reply that holds no session path must fail")
	}
}

func TestMarshalDBusString(t *testing.T) {
	got := marshalDBusString(nil, "/s")
	want := []byte{0x02, 0x00, 0x00, 0x00, '/', 's', 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("marshalDBusString = % x, want % x", got, want)
	}
	// A string starts on a four-byte boundary: the buffer's own offset
	// decides the padding.
	got = marshalDBusString([]byte{0xAA}, "x")
	want = []byte{0xAA, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 'x', 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("marshalDBusString = % x, want % x", got, want)
	}
}

func TestMarshalDBusStringArray(t *testing.T) {
	got := marshalDBusStringArray(nil, [][2]string{{"id", "x"}})
	want := []byte{
		0x0E, 0x00, 0x00, 0x00, // the elements' byte length: 14
		0x00, 0x00, 0x00, 0x00, // padding to the entry's eight-byte alignment
		0x02, 0x00, 0x00, 0x00, 'i', 'd', 0x00, // the key "id"
		0x00,                              // padding to the value's four-byte alignment
		0x01, 0x00, 0x00, 0x00, 'x', 0x00, // the value "x"
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("marshalDBusStringArray = % x, want % x", got, want)
	}
}

func TestMarshalMethodCall(t *testing.T) {
	// One method call, byte for byte: the fixed header, the five header
	// fields (each a struct of a byte and a variant) and the body.
	body := []byte{0x01, 0x00, 0x00, 0x00, 'x', 0x00}
	want := []byte{
		'l', 0x01, 0x00, 0x01, // the endianness, the type, the flags, the version
		0x06, 0x00, 0x00, 0x00, // the body length: 6
		0x07, 0x00, 0x00, 0x00, // the serial: 7
		0x47, 0x00, 0x00, 0x00, // the header fields' byte length: 71
		0x01, 0x01, 'o', 0x00, 0x02, 0x00, 0x00, 0x00, '/', 'p', 0x00, // PATH (eleven bytes)
		0x00, 0x00, 0x00, 0x00, 0x00, // padding to the next field's alignment
		0x02, 0x01, 's', 0x00, 0x01, 0x00, 0x00, 0x00, 'i', 0x00, // INTERFACE (ten bytes)
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // padding
		0x03, 0x01, 's', 0x00, 0x01, 0x00, 0x00, 0x00, 'm', 0x00, // MEMBER (ten bytes)
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // padding
		0x06, 0x01, 's', 0x00, 0x01, 0x00, 0x00, 0x00, 'd', 0x00, // DESTINATION (ten bytes)
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // padding
		0x08, 0x01, 'g', 0x00, 0x01, 's', 0x00, // SIGNATURE (seven bytes)
		0x00,                              // padding to the body's eight-byte boundary
		0x01, 0x00, 0x00, 0x00, 'x', 0x00, // the body
	}
	got := marshalMethodCall(7, "d", "/p", "i", "m", "s", body)
	if !bytes.Equal(got, want) {
		t.Fatalf("marshalMethodCall =\n% x\nwant\n% x", got, want)
	}
}

func TestReadReply(t *testing.T) {
	// A hand-written METHOD_RETURN: the serial it answers and the body's
	// signature.
	message := []byte{
		'l', 0x02, 0x00, 0x01, // the endianness, the type, the flags, the version
		0x0A, 0x00, 0x00, 0x00, // the body length: 10
		0x09, 0x00, 0x00, 0x00, // the message's own serial: 9
		0x0F, 0x00, 0x00, 0x00, // the header fields' byte length: 15
		0x05, 0x01, 'u', 0x00, 0x04, 0x00, 0x00, 0x00, // REPLY_SERIAL: 4
		0x08, 0x01, 'g', 0x00, 0x01, 's', 0x00, // SIGNATURE: "s"
		0x00,                                                  // padding to the body's boundary
		0x05, 0x00, 0x00, 0x00, 'h', 'e', 'l', 'l', 'o', 0x00, // the body
	}
	writer, reader := net.Pipe()
	go func() {
		_, _ = writer.Write(message)
		_ = writer.Close()
	}()
	bus := &dbusConn{conn: reader, rd: bufio.NewReader(reader)}
	reply, err := bus.readReply()
	if err != nil {
		t.Fatalf("readReply: %v", err)
	}
	if reply.typ != 2 {
		t.Fatalf("the reply type = %d", reply.typ)
	}
	if reply.replySerial != 4 {
		t.Fatalf("the serial it answers = %d, want 4", reply.replySerial)
	}
	if reply.signature != "s" {
		t.Fatalf("the body's signature = %q", reply.signature)
	}
	if want := "\x05\x00\x00\x00hello\x00"; string(reply.body) != want {
		t.Fatalf("the body = %q, want %q", reply.body, want)
	}
}

// --- the installed QKey's version -------------------------------------------

// withRelayVersion drives the resolver with a fake platform read for one
// test, and puts the cached answer back afterwards.
func withRelayVersion(t *testing.T, read versionReader) {
	t.Helper()
	previous := platformVersion
	platformVersion = read
	resetRelayVersion()
	t.Cleanup(func() {
		platformVersion = previous
		resetRelayVersion()
	})
}

func TestResolveRelayVersionAcrossPlatforms(t *testing.T) {
	// The same decision on every platform: the platform's own read answers,
	// and what cannot be read falls back.
	cases := []struct {
		platform string
		version  string
	}{
		{"darwin", "9.1.1"},
		{"windows", "9.1.2"},
		{"linux", "9.1.3"},
	}
	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			installed := resolveRelayVersion(func() (string, error) { return tc.version, nil })
			if installed.Source != versionSourceInstall {
				t.Fatalf("source = %q, want %q", installed.Source, versionSourceInstall)
			}
			if installed.Version != tc.version {
				t.Fatalf("version = %q, want %q", installed.Version, tc.version)
			}
			for _, read := range []versionReader{
				func() (string, error) { return "", errors.New("no install here") },
				func() (string, error) { return "   ", nil },
			} {
				missing := resolveRelayVersion(read)
				if missing.Source != versionSourceFallback {
					t.Fatalf("source = %q, want %q", missing.Source, versionSourceFallback)
				}
				if missing.Version != fallbackRelayVersion {
					t.Fatalf("version = %q, want the fallback %q", missing.Version, fallbackRelayVersion)
				}
			}
		})
	}
}

// writeBundle writes a bundle whose property list carries a version.
func writeBundle(t *testing.T, dir, version string) string {
	t.Helper()
	bundle := filepath.Join(dir, "QKey.app")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0o755); err != nil {
		t.Fatalf("write the bundle: %v", err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>top.evtoken.qkey</string>
	<key>CFBundleShortVersionString</key>
	<string>` + version + `</string>
</dict>
</plist>
`
	path := filepath.Join(bundle, "Contents", "Info.plist")
	if err := os.WriteFile(path, []byte(plist), 0o600); err != nil {
		t.Fatalf("write the property list: %v", err)
	}
	return bundle
}

func TestReadBundleVersion(t *testing.T) {
	bundle := writeBundle(t, t.TempDir(), "3.2.1")
	version, err := readBundleVersion(bundle)
	if err != nil {
		t.Fatalf("readBundleVersion: %v", err)
	}
	if version != "3.2.1" {
		t.Fatalf("version = %q, want %q", version, "3.2.1")
	}
	// The resolver, pointed at that bundle.
	withRelayVersion(t, func() (string, error) { return readBundleVersion(bundle) })
	resolved := relayVersion()
	if resolved.Source != versionSourceInstall {
		t.Fatalf("source = %q, want %q", resolved.Source, versionSourceInstall)
	}
	if resolved.Version != "3.2.1" {
		t.Fatalf("version = %q", resolved.Version)
	}
}

func TestReadDesktopEntryVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "qkey.desktop")
	entry := "[Desktop Entry]\nName=QKey\nX-AppImage-Version=7.8.9\nExec=/opt/QKey.AppDir/QKey\n"
	if err := os.WriteFile(path, []byte(entry), 0o600); err != nil {
		t.Fatalf("write the desktop entry: %v", err)
	}
	version, err := readDesktopEntryVersion(path)
	if err != nil {
		t.Fatalf("readDesktopEntryVersion: %v", err)
	}
	if version != "7.8.9" {
		t.Fatalf("version = %q, want %q", version, "7.8.9")
	}
	if _, err := readDesktopEntryVersion(filepath.Join(dir, "missing.desktop")); err == nil {
		t.Fatal("a missing desktop entry must fail")
	}
}

func TestFormatFileVersion(t *testing.T) {
	// 2.8.31.0: the major and the minor in the high word, the build in the
	// low word's high half.
	if got := formatFileVersion(2<<16|8, 31<<16); got != "2.8.31" {
		t.Fatalf("formatFileVersion = %q, want %q", got, "2.8.31")
	}
}

func TestRelayVersionFallsBackWhenNothingIsReadable(t *testing.T) {
	// No bundle at all, a bundle without a property list, and a property
	// list that holds no version: all of them fall back, on every platform.
	empty := t.TempDir()
	broken := filepath.Join(empty, "QKey.app", "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(broken), 0o755); err != nil {
		t.Fatalf("write the bundle: %v", err)
	}
	if err := os.WriteFile(broken, []byte("not a plist"), 0o600); err != nil {
		t.Fatalf("write the property list: %v", err)
	}
	for _, bundle := range []string{
		filepath.Join(empty, "missing.app"),
		filepath.Join(empty, "QKey.app"),
	} {
		withRelayVersion(t, func() (string, error) { return readBundleVersion(bundle) })
		resolved := relayVersion()
		if resolved.Source != versionSourceFallback {
			t.Fatalf("source = %q, want %q", resolved.Source, versionSourceFallback)
		}
		if resolved.Version != fallbackRelayVersion {
			t.Fatalf("version = %q, want the fallback %q", resolved.Version, fallbackRelayVersion)
		}
	}
}

func TestRelayUserAgentCarriesTheResolvedVersion(t *testing.T) {
	withRelayVersion(t, func() (string, error) { return "4.5.6", nil })
	agent := relayUserAgent()
	if runtime.GOOS == "windows" {
		if agent != "" {
			t.Fatalf("a Windows client sends no User-Agent, got %q", agent)
		}
		return
	}
	if !strings.Contains(agent, "4.5.6") {
		t.Fatalf("the User-Agent = %q, want the resolved version in it", agent)
	}
	if runtime.GOOS == "darwin" && agent != "QKey/4.5.6 (macOS)" {
		t.Fatalf("the User-Agent = %q", agent)
	}
}

func TestRelayVersionResolvesOncePerProcess(t *testing.T) {
	var reads int
	withRelayVersion(t, func() (string, error) {
		reads++
		return "5.6.7", nil
	})
	for i := 0; i < 3; i++ {
		if version := relayVersion(); version.Version != "5.6.7" {
			t.Fatalf("version = %q", version.Version)
		}
	}
	if reads != 1 {
		t.Fatalf("the version was read %d times, want 1", reads)
	}
}

// --- the sign-in surface ---------------------------------------------------

// testState opens a throwaway state database the credential can live in.
func testState(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(dir, "state.sqlite"))
	if err != nil {
		t.Fatalf("open the state database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestProbeIsLocalOnly(t *testing.T) {
	home := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the probe called the relay: %s", r.URL.Path)
	}))
	defer server.Close()
	previous := relayBase
	t.Cleanup(func() { relayBase = previous })
	relayBase = server.URL

	sub := qkeySubscription{}
	if check := sub.Probe(context.Background(), subscription.Env{Home: home}); check.State != turn.SignInMissing {
		t.Fatalf("probe state = %v, want SignInMissing", check.State)
	}
	testCredential(t, home)
	if check := sub.Probe(context.Background(), subscription.Env{Home: home}); check.State != turn.SignInUsable {
		t.Fatalf("probe state = %v, want SignInUsable", check.State)
	}
}

func TestStartImportsAndWaitAnswers(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return "plain-token", nil
	}
	sub := qkeySubscription{}
	login, err := sub.Start(context.Background(), subscription.Env{Home: home}, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if login.AuthorizeURL() != "" || login.UserCode() != "" {
		t.Fatal("this sign-in has no address and no code")
	}
	if err := login.Submit(context.Background(), "anything"); err == nil {
		t.Fatal("this sign-in takes nothing to paste")
	}
	if err := login.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	credential, ok, err := loadCredential(context.Background(), nil, home)
	if err != nil || !ok {
		t.Fatalf("load the credential: %v", err)
	}
	if credential.Tokens[goldenCode] != "plain-token" {
		t.Fatal("the import did not store the revealed token")
	}
}

func TestLogoutClearsTheCredentialAndAnswersTheExternalSource(t *testing.T) {
	home := t.TempDir()
	db := testState(t)
	dir := t.TempDir()
	writeQKeyInstall(t, dir)
	t.Setenv("QODR_STATE", dir)
	previous := readSecret
	t.Cleanup(func() { readSecret = previous })
	readSecret = func(ctx context.Context, ref sealedRef) (string, error) {
		return "plain-token", nil
	}
	sub := qkeySubscription{}
	env := subscription.Env{Home: home, DB: db}
	credential, err := importLocal(context.Background())
	if err != nil {
		t.Fatalf("importLocal: %v", err)
	}
	if err := saveCredential(context.Background(), db, home, credential); err != nil {
		t.Fatalf("save the credential: %v", err)
	}
	err = sub.Logout(context.Background(), env)
	if !errors.Is(err, subscription.ErrExternalLogin) {
		t.Fatalf("logout error = %v, want ErrExternalLogin", err)
	}
	if _, ok, err := loadCredential(context.Background(), db, home); err != nil || ok {
		t.Fatalf("the credential survived the logout (ok=%v, err=%v)", ok, err)
	}
	if _, err := os.Stat(credentialPath(home)); !os.IsNotExist(err) {
		t.Fatal("the credential file survived the logout")
	}
}

func TestAccountNamesTheCardMasked(t *testing.T) {
	home := t.TempDir()
	testCredential(t, home)
	sub := qkeySubscription{}
	account, ok, err := sub.Account(context.Background(), subscription.Env{Home: home})
	if err != nil || !ok {
		t.Fatalf("Account: %v (ok=%v)", err, ok)
	}
	if strings.Contains(account.Name, goldenCode) {
		t.Fatalf("the account name carries the full card number: %q", account.Name)
	}
	if account.Name != maskedCode(goldenCode) {
		t.Fatalf("account name = %q, want %q", account.Name, maskedCode(goldenCode))
	}
}

func TestRefreshKeyHasNothingToRefresh(t *testing.T) {
	if err := (qkeySubscription{}).RefreshKey(context.Background(), subscription.Env{}, "row"); !errors.Is(err, subscription.ErrNoKeyToRefresh) {
		t.Fatalf("RefreshKey error = %v, want ErrNoKeyToRefresh", err)
	}
}

func TestThePluginRegistersItself(t *testing.T) {
	if !llm.HasProviderFactory("qkey") {
		t.Fatal("the qkey provider factory is not registered")
	}
}

func TestProvisionWritesOneRowPerOffer(t *testing.T) {
	db := testState(t)
	home := t.TempDir()
	sub := qkeySubscription{}
	offers := offersFromCatalog([]string{"fast", "deepseek-v4-pro"})
	ids, err := sub.Provision(context.Background(), subscription.Env{Home: home, DB: db}, offers, subscription.ProvisionOptions{})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if len(ids) != len(offers) {
		t.Fatalf("rows = %d, want %d", len(ids), len(offers))
	}
}

// transport_test.go proves the authenticated transport: the headers a request
// carries, the body it sends, the origin it refuses, the signature it makes,
// the refusals it answers and the telemetry it leaves clean.
//
// Every server in here is synthetic and every credential is synthetic: no
// real ZCode endpoint is contacted and no real token is read or written.
package zcode

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)

// The second golden material: the credential a refused credential is
// replaced with. Its private cipher was produced by Node's WebCrypto over the
// same inputs as the first one.
const (
	refreshedAPIKeyID = goldenAPIKeyID
	refreshedSecret   = "test-client-secret-0123456789-v2"
	refreshedPAT      = goldenAPIKeyID + "." + refreshedSecret
	refreshedCipher   = "qrvM3e7/ABEiM0RVeeKksEej4VnEiimFNuKpcYhkUpt2bO/TrPiIdb67d9HZrXnICgI1QY8oqVc+pomLs5Cv+H0e73wCD6SpG4k8zL6aDK4z6PnmY2COBfzObiw="
)

// writeJSONStatus answers with one JSON body and a status.
func writeJSONStatus(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// recordedRequest is one request the synthetic vendor saw.
type recordedRequest struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// vendor is the synthetic ZCode the transport tests talk to.
//
// It answers the handshake, the inference and the BigModel endpoints the
// credential refresh needs, and it records every request it saw.
type vendor struct {
	server *httptest.Server

	mu sync.Mutex
	// requests are the inference requests, in order.
	requests []recordedRequest
	// handshakes counts the handshake calls.
	handshakes atomic.Int64
	// bigModelCalls counts the BigModel credential calls.
	bigModelCalls atomic.Int64

	// handshakeStatus is the status the handshake answers with.
	handshakeStatus int
	// inference answers the inference requests, in order; the last answer
	// is used once the list runs out.
	inference []func(w http.ResponseWriter, r *http.Request)
	// mintToken is the token the access-token endpoint mints.
	mintToken string
}

// newVendor starts the synthetic vendor.
func newVendor(t *testing.T) *vendor {
	t.Helper()
	saveKnobs(t)
	v := &vendor{
		handshakeStatus: http.StatusOK,
		mintToken:       refreshedPAT,
	}
	mux := http.NewServeMux()
	mux.HandleFunc(handshakePath, func(w http.ResponseWriter, r *http.Request) {
		v.handshakes.Add(1)
		if v.handshakeStatus != http.StatusOK {
			w.WriteHeader(v.handshakeStatus)
			_, _ = w.Write([]byte(`{"code":500,"msg":"busy"}`))
			return
		}
		// The private cipher belongs to the credential the handshake
		// carries, so the vendor answers with the one that credential's
		// derivation opens.
		cipher := goldenPrivateCipher
		if r.Header.Get(headerAuthorization) == refreshedPAT {
			cipher = refreshedCipher
		}
		writeJSON(w, fmt.Sprintf(`{"code":200,"data":{"privateCipher":%q}}`, cipher))
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		index := len(v.requests)
		v.requests = append(v.requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		v.mu.Unlock()
		answer := func(http.ResponseWriter, *http.Request) {}
		if index < len(v.inference) {
			answer = v.inference[index]
		}
		answer(w, r)
	})
	mux.HandleFunc("/api/biz/", func(w http.ResponseWriter, r *http.Request) {
		v.bigModelCalls.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/getCustomerInfo"):
			writeJSON(w, `{"code":0,"data":{"organizations":[{"id":"org-1","name":"默认机构","projects":[{"id":"proj-1","name":"personal","projectType":"1"}]}]}}`)
		case strings.HasSuffix(r.URL.Path, "/api_keys"):
			writeJSON(w, `{"code":0,"data":{"api_keys":[{"id":"key-1","name":"zcode-api-key"}]}}`)
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			writeJSON(w, fmt.Sprintf(`{"code":0,"data":{"access_token":%q,"expires_in":3600,"expires_at":%d,"enable":true}}`, v.mintToken, time.Now().Add(time.Hour).UnixMilli()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	v.server = httptest.NewServer(mux)
	t.Cleanup(v.server.Close)
	// The credential refresh talks to BigModel: it must talk to the
	// synthetic vendor and to nothing else.
	bigModelBaseURL = v.server.URL
	return v
}

// seen returns the inference requests the vendor saw.
func (v *vendor) seen() []recordedRequest {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]recordedRequest, len(v.requests))
	copy(out, v.requests)
	return out
}

// testCredential is the synthetic sign-in the transport tests use.
//
// Its project access token is the two-segment credential form, and the
// handshake answer opens with that form's derivation.
func testCredential() zcodeCredential {
	return zcodeCredential{
		Version:        credentialVersion,
		JWT:            "zcode-jwt",
		BusinessToken:  "business-token",
		User:           zcodeUser{UserID: "user-1", Name: "Tester"},
		PAT:            goldenAPIKeyID + "." + goldenSecret,
		PATExpiresAt:   time.Now().Add(24 * time.Hour),
		PATFingerprint: fingerprint(goldenAPIKeyID + "." + goldenSecret),
		UpdatedAt:      time.Now().UTC(),
	}
}

// testTransport builds a transport pointed at one vendor, with one synthetic
// sign-in stored.
func testTransport(t *testing.T, v *vendor) *Transport {
	t.Helper()
	db := testState(t)
	home := t.TempDir()
	storeCredential(t, db, home, testCredential())
	transport := newTransport(home, db, v.server.URL, 32000, "", defaultModelEffort)
	return transport
}

// inferenceBody is a request body the Anthropic client would send.
func inferenceBody() []byte {
	return []byte(`{"model":"GLM-5.4","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`)
}

// doRequest sends one request through the transport.
func doRequest(t *testing.T, transport *Transport, ctx context.Context, body []byte) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, transport.BaseURL+zcodeInferencePath, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	return transport.RoundTrip(req)
}

// TestTransportSendsTheProtocolHeaders proves every header the protocol names
// is on the request.
func TestTransportSendsTheProtocolHeaders(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	ctx := llm.WithAgentSessionID(context.Background(), "sess_abc")
	resp, err := doRequest(t, transport, ctx, inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 1 {
		t.Fatalf("the vendor saw %d requests, want 1", len(seen))
	}
	header := seen[0].Header
	want := map[string]string{
		headerAPIKey:         goldenAPIKeyID + "." + goldenSecret,
		headerAuthorization:  "Bearer " + goldenAPIKeyID + "." + goldenSecret,
		headerAnthropicVer:   zcodeAnthropicVersion,
		headerContentType:    "application/json",
		headerUserAgent:      zcodeUserAgent,
		headerReferer:        zcodeReferer,
		headerAppVersion:     protocolVersion,
		headerTitle:          zcodeTitle,
		headerReleaseChannel: zcodeReleaseChannel,
		headerAgent:          zcodeAgent,
		headerSessionID:      "abc",
		headerSessionType:    zcodeSessionTypeMain,
		headerAppID:          zcodeAppID,
		headerClientVersion:  protocolVersion,
	}
	for name, value := range want {
		if got := header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	for _, name := range []string{headerRequestID, headerTraceID, headerClientTs, headerClientSig, headerClientNonce, headerClientPow} {
		if strings.TrimSpace(header.Get(name)) == "" {
			t.Errorf("%s is empty", name)
		}
	}
	for _, name := range []string{headerPlatform, headerOSCategory, headerOSVersion, headerLanguage, headerTimezone} {
		if strings.TrimSpace(header.Get(name)) == "" {
			t.Errorf("%s is empty", name)
		}
	}
	if seen[0].Path != zcodeInferencePath {
		t.Errorf("the path = %q, want %q", seen[0].Path, zcodeInferencePath)
	}
	if v.handshakes.Load() != 1 {
		t.Errorf("the handshake was made %d times, want 1", v.handshakes.Load())
	}
}

// TestTransportMapsTheRequestBody proves the protocol's three fields are on
// the body and that every member the caller sent is still there.
func TestTransportMapsTheRequestBody(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	body := []byte(`{"model":"GLM-5.4","max_tokens":4096,"temperature":0.5,"system":[{"type":"text","text":"be brief","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"hi"}]},{"role":"user","content":"more"}]}`)
	resp, err := doRequest(t, transport, context.Background(), body)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 1 {
		t.Fatalf("the vendor saw %d requests, want 1", len(seen))
	}
	var sent map[string]any
	decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
	decoder.UseNumber()
	if err := decoder.Decode(&sent); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	thinking, ok := sent["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" {
		t.Errorf("thinking = %v, want {\"type\":\"enabled\"}", sent["thinking"])
	}
	outputConfig, ok := sent["output_config"].(map[string]any)
	if !ok || outputConfig["effort"] != defaultModelEffort {
		t.Errorf("output_config = %v, want the default effort %q", sent["output_config"], defaultModelEffort)
	}
	if number, ok := sent["max_tokens"].(json.Number); !ok || number.String() != "4096" {
		t.Errorf("max_tokens = %v, want the caller's own 4096", sent["max_tokens"])
	}
	if _, ok := sent["tools"]; !ok {
		t.Error("the tools were dropped")
	}
	if _, ok := sent["system"]; !ok {
		t.Error("the system prompt was dropped")
	}
	if _, ok := sent["temperature"]; !ok {
		t.Error("the caller's own member was dropped")
	}
	raw := string(seen[0].Body)
	if !strings.Contains(raw, "cache_control") {
		t.Error("the prompt-cache marker was dropped")
	}
	if !strings.Contains(raw, "\"thinking\":\"hmm\"") {
		t.Error("the replayed thinking block was dropped")
	}
}

// TestTransportPrefixesTheSystemSections proves the coding plan's request
// opens with the same two official sections the Start Plan's does: the
// caller's system follows them untouched, a request that names none gets
// the sections alone, and one that already carries them is not prefixed
// twice.
func TestTransportPrefixesTheSystemSections(t *testing.T) {
	callerBlock := func(text string, cacheControl bool) map[string]any {
		block := map[string]any{"type": "text", "text": text}
		if cacheControl {
			block["cache_control"] = map[string]any{"type": "ephemeral"}
		}
		return block
	}
	officialSections := []any{
		callerBlock(startPlanCLIPrefix, false),
		callerBlock(startPlanIdentity, false),
	}

	cases := []struct {
		name    string
		members map[string]any
		check   func(t *testing.T, sent map[string]any)
	}{
		{
			name:    "a string system follows the sections",
			members: map[string]any{"system": "be brief"},
			check: func(t *testing.T, sent map[string]any) {
				system := systemSections(t, sent)
				if len(system) != 3 {
					t.Fatalf("the sent system holds %d sections, want 3", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the first two sections are not the official ones")
				}
				if sectionText(t, system[2]) != "be brief" {
					t.Errorf("the caller's own text = %q, want it right after the sections", sectionText(t, system[2]))
				}
				if _, ok := system[2].(map[string]any)["cache_control"]; ok {
					t.Error("the caller's plain string grew a cache_control")
				}
			},
		},
		{
			name: "a block array keeps the caller's blocks and cache controls",
			members: map[string]any{"system": []any{
				callerBlock("first", true),
				callerBlock("second", false),
			}},
			check: func(t *testing.T, sent map[string]any) {
				system := systemSections(t, sent)
				if len(system) != 4 {
					t.Fatalf("the sent system holds %d sections, want 4", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the official sections are not first")
				}
				if sectionText(t, system[2]) != "first" || sectionText(t, system[3]) != "second" {
					t.Errorf("the caller's sections = %q, %q, want first, second", sectionText(t, system[2]), sectionText(t, system[3]))
				}
				if _, ok := system[2].(map[string]any)["cache_control"]; !ok {
					t.Error("the caller's cache_control was dropped")
				}
			},
		},
		{
			name:    "no system gets the sections alone",
			members: nil,
			check: func(t *testing.T, sent map[string]any) {
				system := systemSections(t, sent)
				if len(system) != 2 {
					t.Fatalf("the sent system holds %d sections, want 2", len(system))
				}
				if sectionText(t, system[0]) != startPlanCLIPrefix || sectionText(t, system[1]) != startPlanIdentity {
					t.Error("the sent system is not the two official sections")
				}
			},
		},
		{
			name: "a system already carrying the sections is left alone",
			members: map[string]any{"system": append(append([]any{}, officialSections...),
				callerBlock("mine", false))},
			check: func(t *testing.T, sent map[string]any) {
				system := systemSections(t, sent)
				if len(system) != 3 {
					t.Fatalf("the sent system holds %d sections, want the caller's own 3", len(system))
				}
				if sectionText(t, system[2]) != "mine" {
					t.Errorf("the caller's section = %q, want mine", sectionText(t, system[2]))
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newVendor(t)
			transport := testTransport(t, v)
			body := map[string]any{
				"model":      "GLM-5.4",
				"max_tokens": 4096,
				"messages":   []any{map[string]any{"role": "user", "content": "hello"}},
			}
			for member, value := range tc.members {
				body[member] = value
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			resp, err := doRequest(t, transport, context.Background(), raw)
			if err != nil {
				t.Fatalf("round trip: %v", err)
			}
			defer resp.Body.Close()
			seen := v.seen()
			if len(seen) != 1 {
				t.Fatalf("the vendor saw %d requests, want 1", len(seen))
			}
			decoder := json.NewDecoder(bytes.NewReader(seen[0].Body))
			decoder.UseNumber()
			var sent map[string]any
			if err := decoder.Decode(&sent); err != nil {
				t.Fatalf("the sent body is not JSON: %v", err)
			}
			tc.check(t, sent)
		})
	}
}

// TestTransportKeepsTheCallersEffort proves a request that names an effort
// keeps it.
func TestTransportKeepsTheCallersEffort(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	transport.Effort = "low"
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	var sent map[string]any
	if err := json.Unmarshal(seen[0].Body, &sent); err != nil {
		t.Fatalf("the sent body is not JSON: %v", err)
	}
	outputConfig, _ := sent["output_config"].(map[string]any)
	if outputConfig["effort"] != "low" {
		t.Errorf("output_config.effort = %v, want low", outputConfig["effort"])
	}
}

// TestTransportRefusesAForeignOrigin proves a request for another origin never
// reaches it.
//
// The check happens before the credential is read and before the base
// transport runs, so the other server receives nothing at all.
func TestTransportRefusesAForeignOrigin(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	var foreign atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreign.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, other.URL+zcodeInferencePath, bytes.NewReader(inferenceBody()))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	// The headers a redirect would have carried over.
	req.Header.Set(headerAuthorization, "Bearer "+goldenSecret)
	req.Header.Set(headerAPIKey, goldenSecret)
	req.Header.Set(headerClientSig, "stale-signature")
	req.Header.Set(headerAppID, zcodeAppID)

	_, err = transport.RoundTrip(req)
	if !errors.Is(err, errForeignOrigin) {
		t.Fatalf("the error = %v, want errForeignOrigin", err)
	}
	if foreign.Load() != 0 {
		t.Errorf("the foreign server received %d requests, want 0", foreign.Load())
	}
	if got := req.Header.Get(headerAuthorization); got != "" {
		t.Errorf("the inherited Authorization header survived: %q", got)
	}
	if got := req.Header.Get(headerAPIKey); got != "" {
		t.Errorf("the inherited api key header survived: %q", got)
	}
	if got := req.Header.Get(headerClientSig); got != "" {
		t.Errorf("the inherited signature header survived: %q", got)
	}
	if got := req.Header.Get(headerAppID); got != "" {
		t.Errorf("the inherited app id header survived: %q", got)
	}
}

// TestTransportReplaysASameOriginRedirect proves a redirect inside this
// origin is followed with the whole body and a fresh signature.
func TestTransportReplaysASameOriginRedirect(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	var redirects atomic.Int64
	v.inference = []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			redirects.Add(1)
			w.Header().Set("Location", v.server.URL+zcodeInferencePath)
			w.WriteHeader(http.StatusTemporaryRedirect)
		},
	}
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, v.server.URL+zcodeInferencePath, bytes.NewReader(inferenceBody()))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the vendor saw %d requests, want 2", len(seen))
	}
	if string(seen[0].Body) != string(seen[1].Body) {
		t.Error("the replayed body differs from the first one")
	}
	if seen[0].Header.Get(headerClientNonce) == seen[1].Header.Get(headerClientNonce) {
		t.Error("the replay carried the first attempt's nonce")
	}
	if seen[0].Header.Get(headerClientSig) == seen[1].Header.Get(headerClientSig) {
		t.Error("the replay carried the first attempt's signature")
	}
}

// TestTransportRefreshesTheKeyAfterASignatureRejection proves the signature
// layer: one refusal makes a new handshake and a new signature.
func TestTransportRefreshesTheKeyAfterASignatureRejection(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	v.inference = []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			writeJSONStatus(w, http.StatusUnauthorized, `{"code":401,"msg":"VERIFY_SIGNATURE_INVALID"}`)
		},
	}
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the vendor saw %d requests, want 2", len(seen))
	}
	if v.handshakes.Load() != 2 {
		t.Errorf("the handshake was made %d times, want 2", v.handshakes.Load())
	}
	if seen[1].Header.Get(headerClientSig) == "" {
		t.Error("the second attempt carried no signature")
	}
	if seen[0].Header.Get(headerClientSig) == seen[1].Header.Get(headerClientSig) {
		t.Error("the second attempt carried the first attempt's signature")
	}
	if v.bigModelCalls.Load() != 0 {
		t.Errorf("the credential was refreshed %d times, want 0", v.bigModelCalls.Load())
	}
}

// TestTransportGoesUnsignedAfterASecondSignatureRejection proves the third
// attempt is the unsigned one.
func TestTransportGoesUnsignedAfterASecondSignatureRejection(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	v.inference = []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			writeJSONStatus(w, http.StatusUnauthorized, `{"code":401,"reason":"VERIFY_SIGNATURE_INVALID"}`)
		},
		func(w http.ResponseWriter, r *http.Request) {
			writeJSONStatus(w, http.StatusUnauthorized, `{"code":401,"data":{"reason":"VERIFY_APIKEY_EXPIRED"}}`)
		},
	}
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 3 {
		t.Fatalf("the vendor saw %d requests, want 3", len(seen))
	}
	last := seen[2].Header
	if last.Get(headerClientSig) != "" {
		t.Errorf("the third attempt carried a signature: %q", last.Get(headerClientSig))
	}
	if last.Get(headerAppID) != "" {
		t.Errorf("the third attempt carried an app id: %q", last.Get(headerAppID))
	}
	if last.Get(headerClientNonce) != "" {
		t.Errorf("the third attempt carried a nonce: %q", last.Get(headerClientNonce))
	}
	if last.Get(headerClientPow) != "" {
		t.Errorf("the third attempt carried a proof of work: %q", last.Get(headerClientPow))
	}
	// The credential still travels: only the signature is gone.
	if last.Get(headerAPIKey) == "" {
		t.Error("the third attempt carried no credential")
	}
}

// TestTransportBypassesSigningOnTheNextRequest proves the bypass survives
// into the next request.
func TestTransportBypassesSigningOnTheNextRequest(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	refuse := func(w http.ResponseWriter, r *http.Request) {
		writeJSONStatus(w, http.StatusUnauthorized, `{"code":401,"msg":"VERIFY_SIGNATURE_INVALID"}`)
	}
	v.inference = []func(w http.ResponseWriter, r *http.Request){refuse, refuse}
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	handshakes := v.handshakes.Load()

	resp2, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("second round trip: %v", err)
	}
	defer resp2.Body.Close()
	seen := v.seen()
	if len(seen) != 4 {
		t.Fatalf("the vendor saw %d requests, want 4", len(seen))
	}
	if seen[3].Header.Get(headerClientSig) != "" {
		t.Errorf("the request after the bypass carried a signature: %q", seen[3].Header.Get(headerClientSig))
	}
	if v.handshakes.Load() != handshakes {
		t.Errorf("the bypass made %d more handshakes, want 0", v.handshakes.Load()-handshakes)
	}
}

// TestTransportSendsUnsignedWhenTheHandshakeFails proves the protocol's own
// fail-open: a handshake that failed still lets the request out.
func TestTransportSendsUnsignedWhenTheHandshakeFails(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	v.handshakeStatus = http.StatusInternalServerError
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 1 {
		t.Fatalf("the vendor saw %d requests, want 1", len(seen))
	}
	if seen[0].Header.Get(headerClientSig) != "" {
		t.Errorf("the request carried a signature: %q", seen[0].Header.Get(headerClientSig))
	}
	if seen[0].Header.Get(headerAPIKey) == "" {
		t.Error("the request carried no credential")
	}
}

// TestTransportFailsClosedOnAnUnreadableCredential proves a credential this
// build cannot read never travels.
func TestTransportFailsClosedOnAnUnreadableCredential(t *testing.T) {
	v := newVendor(t)
	db := testState(t)
	home := t.TempDir()
	creds := testCredential()
	creds.PAT = "not-a-credential"
	storeCredential(t, db, home, creds)
	transport := newTransport(home, db, v.server.URL, 32000, "", defaultModelEffort)
	_, err := doRequest(t, transport, context.Background(), inferenceBody())
	if !errors.Is(err, errInvalidCredential) {
		t.Fatalf("the error = %v, want errInvalidCredential", err)
	}
	if len(v.seen()) != 0 {
		t.Errorf("the vendor saw %d requests, want 0", len(v.seen()))
	}
}

// TestTransportRefreshesTheCredentialOnACredentialRefusal proves the
// credential layer: a refused credential is replaced once and the request is
// replayed whole.
func TestTransportRefreshesTheCredentialOnACredentialRefusal(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	v.inference = []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			writeJSONStatus(w, http.StatusUnauthorized, `{"code":3007,"msg":"the credential was refused"}`)
		},
	}
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the vendor saw %d requests, want 2", len(seen))
	}
	if v.bigModelCalls.Load() == 0 {
		t.Error("the credential was not refreshed")
	}
	if seen[1].Header.Get(headerAPIKey) != refreshedPAT {
		t.Errorf("the replay carried %q, want the refreshed credential", seen[1].Header.Get(headerAPIKey))
	}
	if seen[1].Header.Get(headerClientSig) == "" {
		t.Error("the replay carried no signature")
	}
	if string(seen[0].Body) != string(seen[1].Body) {
		t.Error("the replay carried a different body")
	}
}

// TestTransportReturnsTheSecondCredentialRefusal proves a second refusal is
// the credential's answer.
func TestTransportReturnsTheSecondCredentialRefusal(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	refuse := func(w http.ResponseWriter, r *http.Request) {
		writeJSONStatus(w, http.StatusUnauthorized, `{"code":3007,"msg":"the credential was refused"}`)
	}
	v.inference = []func(w http.ResponseWriter, r *http.Request){refuse, refuse}
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("the status = %d, want the server's own 401", resp.StatusCode)
	}
	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the vendor saw %d requests, want 2", len(seen))
	}
}

// TestTransportRefusesAnOversizedBody proves the body cap.
func TestTransportRefusesAnOversizedBody(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	oversized := bytes.Repeat([]byte("a"), maxRequestBody+1)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, v.server.URL+zcodeInferencePath, bytes.NewReader(oversized))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	_, err = transport.RoundTrip(req)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("the error = %v, want a refusal about the body's size", err)
	}
	if len(v.seen()) != 0 {
		t.Errorf("the vendor saw %d requests, want 0", len(v.seen()))
	}
}

// TestTransportRefusesAMalformedBody proves a body that is not a JSON object
// is refused before it travels.
func TestTransportRefusesAMalformedBody(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	_, err := doRequest(t, transport, context.Background(), []byte("not json at all"))
	if err == nil {
		t.Fatal("the request went out with a body that is not JSON")
	}
	if len(v.seen()) != 0 {
		t.Errorf("the vendor saw %d requests, want 0", len(v.seen()))
	}
}

// TestTransportGivesEachAttemptItsOwnRequestID proves the request id is fresh
// per attempt and the trace id is not.
func TestTransportGivesEachAttemptItsOwnRequestID(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	ctx := withTraceID(context.Background(), "trace-1")
	resp, err := doRequest(t, transport, ctx, inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	resp2, err := doRequest(t, transport, ctx, inferenceBody())
	if err != nil {
		t.Fatalf("second round trip: %v", err)
	}
	defer resp2.Body.Close()
	seen := v.seen()
	if len(seen) != 2 {
		t.Fatalf("the vendor saw %d requests, want 2", len(seen))
	}
	if seen[0].Header.Get(headerRequestID) == seen[1].Header.Get(headerRequestID) {
		t.Error("two attempts shared one request id")
	}
	if seen[0].Header.Get(headerTraceID) != "trace-1" || seen[1].Header.Get(headerTraceID) != "trace-1" {
		t.Errorf("the trace ids are %q and %q, want trace-1", seen[0].Header.Get(headerTraceID), seen[1].Header.Get(headerTraceID))
	}
}

// TestTransportUsesAStableFallbackTraceID proves a request made outside an
// execution still carries a trace id, and the same one.
func TestTransportUsesAStableFallbackTraceID(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	for i := 0; i < 2; i++ {
		resp, err := doRequest(t, transport, context.Background(), inferenceBody())
		if err != nil {
			t.Fatalf("round trip: %v", err)
		}
		defer resp.Body.Close()
	}
	seen := v.seen()
	if seen[0].Header.Get(headerTraceID) == "" {
		t.Fatal("the request carried no trace id")
	}
	if seen[0].Header.Get(headerTraceID) != seen[1].Header.Get(headerTraceID) {
		t.Error("two requests outside an execution carried different trace ids")
	}
}

// TestTransportAnswersACancellation proves a cancelled request stops.
func TestTransportAnswersACancellation(t *testing.T) {
	v := newVendor(t)
	transport := testTransport(t, v)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := doRequest(t, transport, ctx, inferenceBody())
	if err == nil {
		t.Fatal("the cancelled request went out")
	}
}

// TestTransportLeavesTheTelemetryPayloadClean proves the real telemetry
// wrapper never sees a credential.
//
// This is the proof that the wrapper sits above the signing and not below
// it: the payload files are written from the request as the caller wrote it.
func TestTransportLeavesTheTelemetryPayloadClean(t *testing.T) {
	root := t.TempDir()
	log := telemetry.OpenEventLog(root, "test")
	t.Cleanup(func() { _ = log.Close() })
	telemetry.SetDefaultEventLog(log)
	t.Cleanup(func() { telemetry.SetDefaultEventLog(nil) })
	llm.SetHTTPTransportWrapper(telemetry.WrapLLMHTTPTransport)
	t.Cleanup(func() { llm.SetHTTPTransportWrapper(nil) })

	v := newVendor(t)
	transport := testTransport(t, v)
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()

	files, err := filepath.Glob(filepath.Join(root, "logs", "*", "x", "*.gz"))
	if err != nil {
		t.Fatalf("glob payloads: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no payload file was written")
	}
	secrets := []string{
		goldenSecret,
		goldenAPIKeyID + "." + goldenSecret,
		goldenPrivateCipher,
		"Bearer ",
		"X-Client-Sig",
	}
	for _, file := range files {
		content := readGzip(t, file)
		for _, secret := range secrets {
			if strings.Contains(content, secret) {
				t.Errorf("the payload %s carries %q", filepath.Base(file), secret)
			}
		}
	}
}

// readGzip reads one gzip file whole.
func readGzip(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gunzip %s: %v", path, err)
	}
	defer reader.Close()
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

// TestTransportEmitsTheRedactedSigningEvents proves the signing events are
// emitted and that they name nothing secret.
//
// The events are the only trace of the signing this build leaves: they say
// what happened, to which request and where, and never what was signed.
func TestTransportEmitsTheRedactedSigningEvents(t *testing.T) {
	var mu sync.Mutex
	var events []string
	llm.SetDebugLogger(func(topic, message string) {
		if topic != "zcode.client_signing" {
			return
		}
		mu.Lock()
		events = append(events, message)
		mu.Unlock()
	})
	t.Cleanup(func() { llm.SetDebugLogger(nil) })

	v := newVendor(t)
	transport := testTransport(t, v)
	resp, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer resp.Body.Close()
	mu.Lock()
	signed := append([]string(nil), events...)
	mu.Unlock()
	if len(signed) != 1 || !strings.Contains(signed[0], "event=signed_sent") {
		t.Fatalf("the events = %v, want one signed_sent", signed)
	}

	// The second rejection enters the bypass, and the unsigned attempt says
	// so.
	events = nil
	refuse := func(w http.ResponseWriter, r *http.Request) {
		writeJSONStatus(w, http.StatusUnauthorized, `{"code":401,"msg":"VERIFY_SIGNATURE_INVALID"}`)
	}
	// The first request already took the vendor's first answer, so the
	// refusals sit at the two answers that follow it.
	answer := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
	v.inference = []func(w http.ResponseWriter, r *http.Request){answer, refuse, refuse}
	resp2, err := doRequest(t, transport, context.Background(), inferenceBody())
	if err != nil {
		t.Fatalf("second round trip: %v", err)
	}
	defer resp2.Body.Close()
	mu.Lock()
	after := append([]string(nil), events...)
	mu.Unlock()
	joined := strings.Join(after, "\n")
	if !strings.Contains(joined, "event=bypass_entered") {
		t.Errorf("the events = %v, want a bypass_entered", after)
	}
	if !strings.Contains(joined, "event=unsigned_sent") {
		t.Errorf("the events = %v, want an unsigned_sent", after)
	}
	secrets := []string{goldenSecret, goldenAPIKeyID + "." + goldenSecret, goldenPrivateCipher, goldenRequestSignature}
	for _, event := range after {
		for _, secret := range secrets {
			if strings.Contains(event, secret) {
				t.Errorf("the event %q carries a secret", event)
			}
		}
	}
}

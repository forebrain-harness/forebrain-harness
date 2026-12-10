package minimax

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// stubStore is the database-backed credential store as the composition root
// installs it: bytes in, bytes out, keyed by provider id.
type stubStore map[string]json.RawMessage

func (s stubStore) LoadCredentials(_ context.Context, provider string) (json.RawMessage, error) {
	return s[provider], nil
}

func (s stubStore) SaveCredentials(_ context.Context, provider string, raw json.RawMessage) error {
	if raw == nil {
		delete(s, provider)
		return nil
	}
	s[provider] = raw
	return nil
}

func TestTransportForCodeAnnouncesTheAgentIdentity(t *testing.T) {
	var seen http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-1", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Transport: &Transport{Provider: provider, Home: home}}
	ctx := llm.WithAgentSessionID(context.Background(), "session-9")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("x-api-key", "sk-xxx")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()

	for _, want := range []struct{ header, value string }{
		{"Authorization", "Bearer token-1"},
		{"X-Api-Key", PlaceholderAPIKey},
		{"User-Agent", UserAgentCode},
		{"X-Mavis-Agent-Id", "main"},
		{"X-Mavis-Session-Id", "session-9"},
	} {
		if got := seen.Get(want.header); got != want.value {
			t.Fatalf("%s = %q, want %q (headers %v)", want.header, got, want.value, seen)
		}
	}
	_, offset := time.Now().Zone()
	if got, want := seen.Get("X-Mavis-Timezone-Offset"), strconv.Itoa(offset); got != want {
		t.Fatalf("X-Mavis-Timezone-Offset = %q, want %q (seconds east of UTC, the official client's getTimezoneOffset()*-60)", got, want)
	}
}

func TestTransportForPlanDropsThePlaceholderKey(t *testing.T) {
	var seen http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	home := t.TempDir()
	provider := ProviderID(IdentityPlan, RegionCN)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-2", RefreshToken: "refresh-2",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityPlan, Region: RegionCN,
	}); err != nil {
		t.Fatal(err)
	}
	SetClientVersion("9.9.9")
	t.Cleanup(func() { SetClientVersion("") })

	client := &http.Client{Transport: &Transport{Provider: provider, Home: home}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("x-api-key", PlaceholderAPIKey)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
	if got := seen.Get("x-api-key"); got != "" {
		t.Fatalf("x-api-key = %q, want it dropped on the plan grant", got)
	}
	if got := seen.Get("Authorization"); got != "Bearer token-2" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := seen.Get("User-Agent"); got != UserAgentPlanPrefix+"9.9.9" {
		t.Fatalf("User-Agent = %q", got)
	}
	if seen.Get("X-Mavis-Session-Id") != "" {
		t.Fatalf("the plan grant sent agent headers: %v", seen)
	}
}

func TestTransportRefreshesAnExpiringLoginAndStoresTheRotation(t *testing.T) {
	server := &authServer{t: t}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	store := stubStore{}
	SetCredentialsStore(store)
	t.Cleanup(func() { SetCredentialsStore(nil) })

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	saved := Credentials{
		AccessToken: "stale", RefreshToken: "old-refresh",
		ExpiresAt: time.Now().Add(10 * time.Second), Identity: IdentityCode, Region: RegionGlobal,
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	store[provider] = raw

	var seen http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	client := &http.Client{Transport: &Transport{Provider: provider, Home: home}}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
	if got := seen.Get("Authorization"); got != "Bearer fresh" {
		t.Fatalf("Authorization = %q, want the refreshed token", got)
	}
	updated, err := LoadProcessCredentials(context.Background(), home, provider)
	if err != nil {
		t.Fatal(err)
	}
	if updated.AccessToken != "fresh" || updated.RefreshToken != "rotated" {
		t.Fatalf("stored login = %#v, want the rotated pair", updated)
	}
}

func TestTransportReportsAMissingLogin(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer target.Close()
	client := &http.Client{Transport: &Transport{
		Provider: ProviderID(IdentityCode, RegionCN), Home: t.TempDir(),
	}}
	_, err := client.Get(target.URL)
	if err == nil || !strings.Contains(err.Error(), "/connect") {
		t.Fatalf("err = %v, want a login hint", err)
	}
}

// The vendor's global agent host answers clients on the Chinese network with a
// redirect to the domestic host. Following it would arrive without the bearer
// token — an unexplained 401 — so the transport says what happened instead.
func TestTransportReportsAForeignRedirect(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the credential was carried to another host: %s %v", r.URL, r.Header)
	}))
	defer elsewhere.Close()
	redirectTarget := strings.Replace(elsewhere.URL, "127.0.0.1", "localhost", 1)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", redirectTarget+"/mavis/api/v1/llm/v1/messages")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer target.Close()

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-1", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Transport: &Transport{Provider: provider, Home: home}}
	_, err := client.Post(target.URL, "application/json", strings.NewReader("{}"))
	if err == nil {
		t.Fatal("a redirect to another host must not be followed")
	}
	var redirect *RedirectError
	if !errors.As(err, &redirect) {
		t.Fatalf("err = %v, want a RedirectError", err)
	}
	if redirect.From.Hostname() != "127.0.0.1" || redirect.To.Hostname() != "localhost" {
		t.Fatalf("redirect = %s -> %s", redirect.From, redirect.To)
	}
	message := err.Error()
	for _, want := range []string{"localhost", "127.0.0.1", "proxy"} {
		if !strings.Contains(message, want) {
			t.Fatalf("err = %q, want it to name %q and what to do", message, want)
		}
	}
}

// A redirect within the host is the provider's own business: it keeps its
// credential and is followed as usual.
func TestTransportLeavesASameHostRedirectAlone(t *testing.T) {
	var seen http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			seen = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Location", "/moved")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer target.Close()

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-1", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Transport: &Transport{Provider: provider, Home: home}}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
	if got := seen.Get("Authorization"); got != "Bearer token-1" {
		t.Fatalf("Authorization = %q after the same-host redirect", got)
	}
}

// The site rule is the HTTP client's own: a redirect within the domain or to a
// subdomain of it keeps the credential; a sibling domain is another account
// system and does not.
func TestSameSite(t *testing.T) {
	for _, test := range []struct {
		from, to string
		want     bool
	}{
		{"agent.minimax.io", "agent.minimax.io", true},
		{"agent.minimax.io", "llm.agent.minimax.io", true},
		{"llm.agent.minimax.io", "agent.minimax.io", true},
		{"agent.minimax.io", "matrix.minimax.io", false},
		{"agent.minimax.io", "agent.minimaxi.com", false},
		{"agent.minimax.io", "agent.minimax.cn", false},
		{"agent.minimax.io", "example.invalid", false},
	} {
		if got := sameSite(test.from, test.to); got != test.want {
			t.Fatalf("sameSite(%q, %q) = %v, want %v", test.from, test.to, got, test.want)
		}
	}
}

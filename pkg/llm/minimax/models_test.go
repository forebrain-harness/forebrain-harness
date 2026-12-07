package minimax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseModelListReadsBothShapes(t *testing.T) {
	anthropic := []byte(`{"data":[{"id":"MiniMax-M3.1-Flash","display_name":"M3.1 Flash"},{"id":"MiniMax-M3"}],"has_more":false}`)
	models, err := parseModelList(anthropic)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(models) != 2 || models[0].ID != "MiniMax-M3.1-Flash" || models[0].Name != "M3.1 Flash" || models[1].ID != "MiniMax-M3" {
		t.Fatalf("models = %#v", models)
	}
	bare, err := parseModelList([]byte(`{"models":["MiniMax-M3",{"id":"MiniMax-M4","name":"M4"}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(bare) != 2 || bare[1].Name != "M4" {
		t.Fatalf("models = %#v", bare)
	}
	if _, err := parseModelList([]byte(`{"object":"list"}`)); err == nil {
		t.Fatal("a body with neither member must be an error")
	}
	if _, err := parseModelList([]byte(`{"data":[{"id":""}]}`)); err != nil {
		t.Fatalf("an empty id is dropped, not fatal: %v", err)
	}
}

func TestFetchModelsAuthenticatesAndReadsTheListing(t *testing.T) {
	inference := InferenceBase(IdentityCode, RegionGlobal)
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"MiniMax-M3.1-Flash"},{"id":"MiniMax-M3"}]}`))
	}))
	defer srv.Close()
	old := inferenceHosts[IdentityCode]
	inferenceHosts[IdentityCode] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
	t.Cleanup(func() { inferenceHosts[IdentityCode] = old })

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-1", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(provider, home)
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.FetchModels(context.Background())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(models) != 2 || models[0].ID != "MiniMax-M3.1-Flash" {
		t.Fatalf("models = %#v", models)
	}
	if got := seen.Get("Authorization"); got != "Bearer token-1" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := seen.Get("User-Agent"); got != UserAgentCode {
		t.Fatalf("User-Agent = %q", got)
	}
	if inference == "" {
		t.Fatal("no inference base for the Code grant")
	}
}

func TestFetchModelsNoModelsIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	old := inferenceHosts[IdentityPlan]
	inferenceHosts[IdentityPlan] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
	t.Cleanup(func() { inferenceHosts[IdentityPlan] = old })

	home := t.TempDir()
	provider := ProviderID(IdentityPlan, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "token-1", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityPlan, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(provider, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchModels(context.Background()); err == nil {
		t.Fatal("an empty listing must be reported, not sold as a plan with no models")
	}
}

func TestParseProviderRoundTripsEveryID(t *testing.T) {
	for _, provider := range ProviderIDs() {
		ident, region, ok := ParseProvider(provider)
		if !ok {
			t.Fatalf("%q does not parse", provider)
		}
		if got := ProviderID(ident, region); got != provider {
			t.Fatalf("%q round-trips to %q", provider, got)
		}
	}
	if _, _, ok := ParseProvider("minimax"); ok {
		t.Fatal("the API-key provider must not parse as a sign-in")
	}
	if _, _, ok := ParseProvider("minimax-mcode-eu"); ok {
		t.Fatal("an unknown region must not parse")
	}
}

func TestEveryProviderHasHosts(t *testing.T) {
	for _, provider := range ProviderIDs() {
		ident, region, _ := ParseProvider(provider)
		if AccountBase(ident, region) == "" || InferenceBase(ident, region) == "" || QuotaURL(ident, region) == "" {
			t.Fatalf("%q is missing a host", provider)
		}
		if CredentialsFile(provider) == "" || DefaultPath("/home", provider) == "" {
			t.Fatalf("%q has no credentials path", provider)
		}
	}
}

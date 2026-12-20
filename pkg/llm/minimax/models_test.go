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

func TestFetchModelsReadsTheMiniMaxCodeSnapshot(t *testing.T) {
	for _, tc := range []struct {
		region Region
		param  string
	}{
		{RegionGlobal, "en"},
		{RegionCN, "cn"},
	} {
		t.Run(string(tc.region), func(t *testing.T) {
			var seen *http.Request
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = r.Clone(r.Context())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"version":"1.0","ttlSeconds":300,"providers":[{"providerId":"minimax","config":{"models":{` +
					`"MiniMax-M3":{"name":"M3","limit":{"context":512000},"context_window_options":[512000,1000000]},` +
					`"DeepSeek-Flash":{"name":"DeepSeek-Flash-1214","limit":{"context":400000},"context_window_options":[1000000,400000]},` +
					`"MiniMax-M4":{"name":"M4","limit":{"context":400000},"context_window_options":[400000,1000000]},` +
					`"MiniMax-M3.1-Flash":{"name":"M3.1-Flash","limit":{"context":512000},"context_window_options":[512000,1000000]}},` +
					`"model_order":["MiniMax-M4","DeepSeek-Flash","MiniMax-M3.1-Flash","MiniMax-M3"]}}]}`))
			}))
			defer srv.Close()
			old := inferenceHosts[IdentityCode]
			inferenceHosts[IdentityCode] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
			t.Cleanup(func() { inferenceHosts[IdentityCode] = old })

			home := t.TempDir()
			provider := ProviderID(IdentityCode, tc.region)
			if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
				AccessToken: "token-1", RefreshToken: "refresh-1",
				ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: tc.region,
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
			want := []ModelInfo{
				{ID: "MiniMax-M4", Name: "M4", ContextWindow: 1000000},
				{ID: "DeepSeek-Flash", Name: "DeepSeek-Flash-1214", ContextWindow: 1000000},
				{ID: "MiniMax-M3.1-Flash", Name: "M3.1-Flash", ContextWindow: 1000000},
				{ID: "MiniMax-M3", Name: "M3", ContextWindow: 1000000},
			}
			if len(models) != len(want) {
				t.Fatalf("models = %#v", models)
			}
			for i := range want {
				if models[i] != want[i] {
					t.Fatalf("models[%d] = %#v, want %#v", i, models[i], want[i])
				}
			}
			if seen == nil || seen.URL.Path != "/mavis/api/v1/models" {
				t.Fatalf("path = %v", seen)
			}
			if got := seen.URL.Query().Get("region"); got != tc.param {
				t.Fatalf("region = %q, want %q", got, tc.param)
			}
			if got := seen.URL.Query().Get("buildEnv"); got != "prod" {
				t.Fatalf("buildEnv = %q", got)
			}
			if got := seen.Header.Get("Authorization"); got != "Bearer token-1" {
				t.Fatalf("Authorization = %q", got)
			}
			if got := seen.Header.Get("User-Agent"); got != UserAgentCode {
				t.Fatalf("User-Agent = %q", got)
			}
		})
	}
}

func TestParseModelSnapshotOrdersModelsAndRejectsAMissingProvider(t *testing.T) {
	models, err := parseModelSnapshot([]byte(`{"providers":[{"providerId":"minimax","config":{"models":{` +
		`"Z-Model":{"name":"Z"},` +
		`"A-Model":{"name":"A"},` +
		`"Listed":{"name":"L"}},` +
		`"model_order":["Listed","Unknown"]}}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(models) != 3 || models[0].ID != "Listed" || models[1].ID != "A-Model" || models[2].ID != "Z-Model" {
		t.Fatalf("models = %#v", models)
	}
	if _, err := parseModelSnapshot([]byte(`{"providers":[{"providerId":"other","config":{"models":{"X":{}}}}]}`)); err == nil {
		t.Fatal("a snapshot without the minimax provider must be an error")
	}
	if _, err := parseModelSnapshot([]byte(`not json`)); err == nil {
		t.Fatal("malformed JSON must be an error")
	}
}

// A context window stated as a range takes its maximum: limit.context and every
// context_window_options entry are all candidates (owner 2026-12-20).
func TestMaxContextWindowTakesTheRangeMaximum(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   int64
		options []int64
		want    int64
	}{
		{"range", 400000, []int64{400000, 1000000}, 1000000},
		{"unsorted", 400000, []int64{1000000, 400000}, 1000000},
		{"limit-is-max", 1000000, []int64{400000, 512000}, 1000000},
		{"options-only", 0, []int64{400000, 1000000}, 1000000},
		{"limit-only", 512000, nil, 512000},
		{"none", 0, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := maxContextWindow(tc.limit, tc.options); got != tc.want {
				t.Fatalf("maxContextWindow(%d, %v) = %d, want %d", tc.limit, tc.options, got, tc.want)
			}
		})
	}
}

func TestFetchModelsAuthenticatesAndReadsTheListing(t *testing.T) {
	var seenPath string
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"MiniMax-M3.1-Flash"},{"id":"MiniMax-M3"}]}`))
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
	models, err := client.FetchModels(context.Background())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(models) != 2 || models[0].ID != "MiniMax-M3.1-Flash" {
		t.Fatalf("models = %#v", models)
	}
	if seenPath != "/v1/models" {
		t.Fatalf("path = %q", seenPath)
	}
	if got := seen.Get("Authorization"); got != "Bearer token-1" {
		t.Fatalf("Authorization = %q", got)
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

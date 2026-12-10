package minimax

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// withMatrix points one identity's account API at a test server and restores the
// package table afterwards.
func withMatrix(t *testing.T, ident Identity, srv *httptest.Server) {
	t.Helper()
	old := matrixOrigins[ident]
	matrixOrigins[ident] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
	t.Cleanup(func() { matrixOrigins[ident] = old })
}

// accountPayload is the identity read's answer as the account API sends it: an
// account without an address (every Code account seen so far), named by its
// display name.
const accountPayload = `{"data":{"userInfo":{"name":"Bin Wu","email":"","realUserID":"586935738812911618",` +
	`"subUserName":"Bin Wu"}},"statusInfo":{"code":0,"httpCode":0,"message":"Success"}}`

func TestFetchAccountNameReadsTheIdentityRead(t *testing.T) {
	var seen *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Clone(context.Background())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(accountPayload))
	}))
	defer srv.Close()
	withMatrix(t, IdentityCode, srv)

	name, err := fetchAccountName(context.Background(), IdentityCode, RegionGlobal, "mmoat_token")
	if err != nil {
		t.Fatalf("read name: %v", err)
	}
	if name != "Bin Wu" {
		t.Fatalf("name = %q, want the display name", name)
	}
	if seen == nil {
		t.Fatal("the account API was never asked")
	}
	if seen.URL.Path != accountInfoPath {
		t.Fatalf("path = %q, want %q", seen.URL.Path, accountInfoPath)
	}
	query := seen.URL.Query()
	for key, want := range map[string]string{
		"device_platform": "mcode",
		"client":          "mcode",
		"browser_name":    "mcode",
		"lang":            "en",
		"user_id":         "0",
	} {
		if got := query.Get(key); got != want {
			t.Fatalf("query %s = %q, want %q (%s)", key, got, want, seen.URL.RawQuery)
		}
	}
	if got := seen.Header.Get("Authorization"); got != "Bearer mmoat_token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := seen.Header.Get("User-Agent"); got != accountUserAgent {
		t.Fatalf("User-Agent = %q, want %q", got, accountUserAgent)
	}
	for _, header := range []string{"yy", "x-timestamp", "x-signature"} {
		if seen.Header.Get(header) == "" {
			t.Fatalf("%s is missing; the account API signs this read (%v)", header, seen.Header)
		}
	}
	if seen.Header.Get("x-timestamp") == "" || strings.Contains(seen.Header.Get("x-timestamp"), "-") {
		t.Fatalf("x-timestamp = %q, want the request's Unix second", seen.Header.Get("x-timestamp"))
	}

	// The domestic row asks in Chinese, as the official client does.
	if target, err := accountInfoURL("https://agent.minimaxi.com", RegionCN, time.Now()); err != nil {
		t.Fatal(err)
	} else if got := target.Query().Get("lang"); got != "zh" {
		t.Fatalf("domestic lang = %q, want zh", got)
	}
}

func TestParseAccountNamePrefersTheAddress(t *testing.T) {
	name, err := parseAccountName([]byte(`{"data":{"userInfo":{"name":"Bin Wu","email":"bin@example.test"}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if name != "bin@example.test" {
		t.Fatalf("name = %q, want the address the person recognizes", name)
	}

	if _, err := parseAccountName([]byte(`{"statusInfo":{"code":1004,"message":"token is required"}}`)); err == nil {
		t.Fatal("a refused read must not answer a name")
	}
	if _, err := parseAccountName([]byte(`{"data":{"userInfo":{}}}`)); err == nil {
		t.Fatal("an account that names nobody is an error, not an empty name")
	}
}

// The CLI grant publishes no identity endpoint: nothing to read, nothing wrong.
func TestFetchAccountNameSkipsGrantsWithoutAnAccountAPI(t *testing.T) {
	name, err := fetchAccountName(context.Background(), IdentityPlan, RegionGlobal, "token")
	if err != nil || name != "" {
		t.Fatalf("name = %q, err = %v, want no name and no error", name, err)
	}
}

func TestAccountNameRemembersWhatTheAccountAPIRead(t *testing.T) {
	store := stubStore{}
	SetCredentialsStore(store)
	t.Cleanup(func() { SetCredentialsStore(nil) })

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	if err := SaveProcessCredentials(context.Background(), home, provider, Credentials{
		AccessToken: "mmoat_token", RefreshToken: "mmort_refresh",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(accountPayload))
	}))
	withMatrix(t, IdentityCode, srv)

	name, err := AccountName(context.Background(), home, provider)
	if err != nil || name != "Bin Wu" {
		t.Fatalf("name = %q, err = %v", name, err)
	}
	stored, err := LoadProcessCredentials(context.Background(), home, provider)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Account != "Bin Wu" {
		t.Fatalf("stored account = %q, want the name kept with the login", stored.Account)
	}
	if stored.AccessToken != "mmoat_token" || stored.RefreshToken != "mmort_refresh" {
		t.Fatalf("stored login = %#v, want the tokens left alone", stored)
	}

	// Asked again with the account API gone: the login answers locally now.
	srv.Close()
	name, err = AccountName(context.Background(), home, provider)
	if err != nil || name != "Bin Wu" {
		t.Fatalf("name = %q, err = %v, want the remembered name", name, err)
	}

	raw := store[provider]
	var decoded Credentials
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Scope != "" && decoded.Account != "Bin Wu" {
		t.Fatalf("stored row = %#v", decoded)
	}
}

// A name read against a token that has since been refreshed must not resurrect
// the old pair: the refresh token it names is already dead.
func TestRememberAccountNameLeavesARotatedLoginAlone(t *testing.T) {
	store := stubStore{}
	SetCredentialsStore(store)
	t.Cleanup(func() { SetCredentialsStore(nil) })

	home := t.TempDir()
	provider := ProviderID(IdentityCode, RegionGlobal)
	rotated := Credentials{
		AccessToken: "mmoat_new", RefreshToken: "mmort_new",
		ExpiresAt: time.Now().Add(time.Hour), Identity: IdentityCode, Region: RegionGlobal,
	}
	if err := SaveProcessCredentials(context.Background(), home, provider, rotated); err != nil {
		t.Fatal(err)
	}

	rememberAccountName(context.Background(), home, provider, "mmoat_old", "Bin Wu")

	stored, err := LoadProcessCredentials(context.Background(), home, provider)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "mmoat_new" || stored.RefreshToken != "mmort_new" {
		t.Fatalf("stored login = %#v, want the rotated pair untouched", stored)
	}
	if stored.Account != "" {
		t.Fatalf("stored account = %q, want the stale read dropped", stored.Account)
	}
}

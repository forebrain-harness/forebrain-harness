package minimax

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// authServer is a stand-in account server: the two device-code shapes, the
// polling answers a real server gives, and the token/revoke grants.
type authServer struct {
	t *testing.T

	mu sync.Mutex
	// deviceShape "standard" answers device_code/expires_in/interval; "account"
	// answers the CLI grant's user_code/expired_in/interval-in-ms/state.
	deviceShape string
	// polls is what the token endpoint answers before it succeeds, one entry
	// per request; "pending" is the ordinary wait.
	polls []string
	// tokenBody overrides the success answer.
	tokenBody map[string]any
	// accountName is who the account API says the login belongs to; empty
	// answers 404, which is what a server without an identity read does.
	accountName string
	// status overrides the HTTP status of the device request.
	status int

	requests []map[string]string
	bodies   map[string]string // path -> last form body
}

func (s *authServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form := map[string]string{}
		for key, values := range r.PostForm {
			form[key] = values[0]
		}
		s.mu.Lock()
		// Only the grant's own endpoints are recorded: the account API read a
		// login makes afterwards carries no form and is not this server's
		// business.
		if strings.HasPrefix(r.URL.Path, "/oauth2/") {
			s.requests = append(s.requests, form)
		}
		if s.bodies == nil {
			s.bodies = map[string]string{}
		}
		s.bodies[r.URL.Path] = r.PostForm.Encode()
		shape := s.deviceShape
		status := s.status
		tokenBody := s.tokenBody
		accountName := s.accountName
		s.mu.Unlock()

		switch r.URL.Path {
		case "/oauth2/device/code":
			if status != 0 && status != http.StatusOK {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"base_resp":{"status_code":1001,"status_msg":"denied"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if shape == "account" {
				_, _ = w.Write([]byte(`{"base_resp":{"status_code":0},"expired_in":` +
					strconv.FormatInt(time.Now().Add(10*time.Minute).UnixMilli(), 10) +
					`,"interval":3000,"state":"` + form["state"] + `","user_code":"ABCD-EFGH",` +
					`"verification_uri":"https://account.example/oauth-authorize?user_code=ABCD-EFGH"}`))
				return
			}
			_, _ = w.Write([]byte(`{"device_code":"dev-123","expires_in":300,"interval":0,` +
				`"user_code":"WXYZ-1234","verification_uri":"https://account.example/oauth-authorize",` +
				`"verification_uri_complete":"https://account.example/oauth-authorize?user_code=WXYZ-1234"}`))
		case "/oauth2/token":
			s.mu.Lock()
			var poll string
			if len(s.polls) > 0 {
				poll, s.polls = s.polls[0], s.polls[1:]
			}
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch poll {
			case "pending":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"not yet"}`))
			case "denied":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"access_denied"}`))
			case "slow_down":
				_, _ = w.Write([]byte(`{"error":"slow_down"}`))
			}
			if poll == "pending" || poll == "denied" || poll == "slow_down" {
				return
			}
			if tokenBody != nil {
				_ = json.NewEncoder(w).Encode(tokenBody)
				return
			}
			if strings.Contains(r.PostForm.Encode(), "grant_type=refresh_token") {
				_, _ = w.Write([]byte(`{"access_token":"fresh","refresh_token":"rotated","expires_in":3600,"token_type":"bearer","scope":"agent.default"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600,` +
				`"token_type":"bearer","scope":"agent.default"}`))
		case "/v1/api/user/info":
			if accountName == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"userInfo":{"name":"` + accountName + `","email":""}},` +
				`"statusInfo":{"code":0,"message":"Success"}}`))
		case "/oauth2/revoke":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// withServer points every account host of one identity at a test server and
// restores the package tables afterwards. The account API answers 404 there, so
// a login in these tests stores the token and reads no name — the identity read
// has its own tests.
func withServer(t *testing.T, ident Identity, srv *httptest.Server) {
	t.Helper()
	oldAccount := accountHosts[ident]
	accountHosts[ident] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
	oldMatrix := matrixOrigins[ident]
	matrixOrigins[ident] = map[Region]string{RegionGlobal: srv.URL, RegionCN: srv.URL}
	oldFloor := devicePollFloor
	devicePollFloor = 5 * time.Millisecond
	t.Cleanup(func() {
		accountHosts[ident] = oldAccount
		matrixOrigins[ident] = oldMatrix
		devicePollFloor = oldFloor
	})
}

func TestLoginDeviceFlowStoresTheStandardGrant(t *testing.T) {
	server := &authServer{t: t, polls: []string{"pending"}}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	home := t.TempDir()
	var info LoginInfo
	var stages []LoginStage
	opened := ""
	creds, err := LoginDeviceFlow(context.Background(), home, ProviderID(IdentityCode, RegionGlobal), nil,
		func(url string) error { opened = url; return nil },
		func(got LoginInfo) { info = got },
		func(stage LoginStage) { stages = append(stages, stage) })
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if opened != info.VerificationURL || !strings.Contains(opened, "user_code=WXYZ-1234") {
		t.Fatalf("browser opened %q, want the prefilled verification URL %q", opened, info.VerificationURL)
	}
	if info.UserCode != "WXYZ-1234" {
		t.Fatalf("user code = %q", info.UserCode)
	}
	if want := []LoginStage{LoginStageRequestingCode, LoginStageWaitingAuthorization, LoginStageFinishing}; len(stages) != len(want) {
		t.Fatalf("stages = %v, want %v", stages, want)
	} else {
		for i := range want {
			if stages[i] != want[i] {
				t.Fatalf("stages = %v, want %v", stages, want)
			}
		}
	}
	if creds.AccessToken != "access-1" || creds.RefreshToken != "refresh-1" {
		t.Fatalf("credentials = %#v", creds)
	}
	if creds.Identity != IdentityCode || creds.Region != RegionGlobal {
		t.Fatalf("credentials identity/region = %q/%q", creds.Identity, creds.Region)
	}
	if time.Until(creds.ExpiresAt) < 50*time.Minute {
		t.Fatalf("expires at = %v, want about an hour", creds.ExpiresAt)
	}
	stored, err := LoadProcessCredentials(context.Background(), home, ProviderID(IdentityCode, RegionGlobal))
	if err != nil || stored.AccessToken != "access-1" {
		t.Fatalf("stored = %#v, %v", stored, err)
	}
	// The Code grant asks for the audience and replays the PKCE verifier the
	// device request minted.
	first := server.requests[0]
	if first["client_id"] != codeClientID || first["scope"] != codeScope || first["audience"] != codeAudience {
		t.Fatalf("device request = %v", first)
	}
	if first["code_challenge"] == "" || first["code_challenge_method"] != "S256" {
		t.Fatalf("device request carries no PKCE challenge: %v", first)
	}
	polled := server.requests[len(server.requests)-1]
	if polled["device_code"] != "dev-123" || polled["code_verifier"] == "" {
		t.Fatalf("token request = %v", polled)
	}
}

func TestLoginDeviceFlowReadsTheAccountShape(t *testing.T) {
	server := &authServer{t: t, deviceShape: "account"}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityPlan, srv)

	creds, err := LoginDeviceFlow(context.Background(), t.TempDir(), ProviderID(IdentityPlan, RegionCN), nil,
		func(string) error { return nil }, nil, nil)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if creds.AccessToken != "access-1" {
		t.Fatalf("credentials = %#v", creds)
	}
	first := server.requests[0]
	if first["client_id"] != planClientID || first["scope"] != planScope || first["state"] == "" {
		t.Fatalf("device request = %v", first)
	}
	if first["audience"] != "" {
		t.Fatalf("the plan grant sent an audience: %v", first)
	}
	// The older shape has no device code: polling names the user code.
	for _, request := range server.requests[1:] {
		if request["grant_type"] == "" {
			continue
		}
		if request["user_code"] != "ABCD-EFGH" || request["device_code"] != "" {
			t.Fatalf("token request = %v", request)
		}
		return
	}
	t.Fatal("the flow never polled the token endpoint")
}

// The Code grant's token names nobody, so the login stores the name the account
// API gives: that is what the settings page shows beside the row.
func TestLoginDeviceFlowKeepsTheAccountName(t *testing.T) {
	server := &authServer{t: t, accountName: "Bin Wu"}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	home := t.TempDir()
	credentials, err := LoginDeviceFlow(context.Background(), home, ProviderID(IdentityCode, RegionGlobal), nil,
		func(string) error { return nil }, nil, nil)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if credentials.Account != "Bin Wu" {
		t.Fatalf("account = %q, want the name the account API gave", credentials.Account)
	}
	stored, err := LoadProcessCredentials(context.Background(), home, ProviderID(IdentityCode, RegionGlobal))
	if err != nil || stored.Account != "Bin Wu" {
		t.Fatalf("stored = %#v, %v", stored, err)
	}
}

func TestLoginDeviceFlowReportsADenial(t *testing.T) {
	server := &authServer{t: t, polls: []string{"denied"}}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	_, err := LoginDeviceFlow(context.Background(), t.TempDir(), ProviderID(IdentityCode, RegionGlobal), nil,
		func(string) error { return nil }, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err = %v, want a denial", err)
	}
}

func TestLoginDeviceFlowCancelledStoresNothing(t *testing.T) {
	server := &authServer{t: t, polls: []string{"pending", "pending", "pending", "pending", "pending"}}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err := LoginDeviceFlow(ctx, home, ProviderID(IdentityCode, RegionGlobal), nil,
		func(string) error { return nil }, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, err := LoadProcessCredentials(context.Background(), home, ProviderID(IdentityCode, RegionGlobal)); err == nil {
		t.Fatal("a canceled login stored credentials")
	}
}

func TestRefreshRotatesAndReportsADeadGrant(t *testing.T) {
	server := &authServer{t: t}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityCode, srv)

	updated, err := refresh(context.Background(), Credentials{
		AccessToken: "old", RefreshToken: "old-refresh", Identity: IdentityCode, Region: RegionGlobal,
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if updated.AccessToken != "fresh" || updated.RefreshToken != "rotated" {
		t.Fatalf("refreshed = %#v", updated)
	}
	if body := server.bodies["/oauth2/token"]; !strings.Contains(body, "grant_type=refresh_token") ||
		!strings.Contains(body, "audience=agent-backend") {
		t.Fatalf("refresh body = %q", body)
	}

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer dead.Close()
	accountHosts[IdentityCode] = map[Region]string{RegionGlobal: dead.URL, RegionCN: dead.URL}
	t.Cleanup(func() {
		accountHosts[IdentityCode] = map[Region]string{
			RegionGlobal: "https://account.minimax.io", RegionCN: "https://account.minimax.cn",
		}
	})
	_, err = refresh(context.Background(), Credentials{RefreshToken: "gone", Identity: IdentityCode, Region: RegionGlobal})
	var api *llm.APIError
	if !errors.As(err, &api) || api.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err = %v, want a 401", err)
	}
}

func TestRevokePostsTheRefreshToken(t *testing.T) {
	server := &authServer{t: t}
	srv := httptest.NewServer(server.handler())
	defer srv.Close()
	withServer(t, IdentityPlan, srv)

	if err := Revoke(context.Background(), IdentityPlan, RegionGlobal, "refresh-1"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	body := server.bodies["/oauth2/revoke"]
	if !strings.Contains(body, "token=refresh-1") || !strings.Contains(body, "client_id="+planClientID) {
		t.Fatalf("revoke body = %q", body)
	}
}

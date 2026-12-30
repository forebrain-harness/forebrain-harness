package gateway

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestControlPlaneTokenFromRequest(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer abc")
	if got := ControlPlaneTokenFromRequest(r); got != "abc" {
		t.Fatalf("got %q", got)
	}
	r.Header.Del("Authorization")
	r.Header.Set("X-API-Key", "def")
	if got := ControlPlaneTokenFromRequest(r); got != "def" {
		t.Fatalf("got %q", got)
	}
	if got := ControlPlaneTokenFromRequest(nil); got != "" {
		t.Fatalf("nil request should return empty, got %q", got)
	}
}

func TestControlPlaneTokenFromRequestFallbacks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		auth   string
		apiKey string
		want   string
	}{
		{
			name: "non bearer auth falls through to api key",
			auth: "Basic abc",
			want: "",
		},
		{
			name: "blank bearer falls through to api key",
			auth: "Bearer   ",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.auth != "" {
				r.Header.Set("Authorization", tt.auth)
			}
			if tt.apiKey != "" {
				r.Header.Set("X-API-Key", tt.apiKey)
			}
			if got := ControlPlaneTokenFromRequest(r); got != tt.want {
				t.Fatalf("ControlPlaneTokenFromRequest = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestControlPlaneAuthorized(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer secret")
	if !ControlPlaneAuthorized(r, "secret") {
		t.Fatal("expected authorized")
	}
	if ControlPlaneAuthorized(r, "other") {
		t.Fatal("expected unauthorized")
	}
	if !ControlPlaneAuthorized(nil, "") {
		t.Fatal("empty expected should authorize")
	}
}

func tokenAuthEnv(token string) *process.Environment {
	return (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(&appcfg.Root{
		Gateway: appcfg.Gateway{
			Auth: appcfg.GatewayAuth{Token: token},
		},
	})
}

// tokenAuthEnvWithTrustedProxies is tokenAuthEnv with gateway.trusted_proxies
// set to the entries the test wants the chain to build its resolver from.
func tokenAuthEnvWithTrustedProxies(token string, trustedProxies []string) *process.Environment {
	return (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(&appcfg.Root{
		Gateway: appcfg.Gateway{
			Auth:           appcfg.GatewayAuth{Token: token},
			TrustedProxies: trustedProxies,
		},
	})
}

func TestControlPlaneHTTPMiddlewareUsesGatewayAuthToken(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	called := false
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
	req.Header.Set("Authorization", "Bearer gw-secret")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	if !called {
		t.Fatal("expected wrapped handler to be called")
	}
}

func TestControlPlaneHTTPMiddlewareRejectsWrongGatewayToken(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
	req.Header.Set("Authorization", "Bearer wrong-secret")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestControlPlaneHTTPMiddlewareRejectsMissingGatewayToken(t *testing.T) {
	env := tokenAuthEnv("")
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestControlPlaneHTTPMiddlewareAcceptsWebSessionCookie(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	called := false
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
	req.AddCookie(&http.Cookie{Name: webSessionCookieName("gw-secret"), Value: webSessionValue("gw-secret")})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	if !called {
		t.Fatal("expected wrapped handler to be called")
	}
}

func TestControlPlaneHTTPMiddlewareRejectsForgedWebSessionCookie(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
	req.AddCookie(&http.Cookie{Name: webSessionCookieName("gw-secret"), Value: "forged"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

// A page on another port of the same host is same-site, so the browser
// attaches the Strict cookie to its POST; the Origin it stamps is what keeps
// that page from acting with the user's session. Header credentials are not
// attached by browsers and stay origin-agnostic.
func TestControlPlaneHTTPMiddlewareRefusesCrossOriginCookieWrites(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	cookie := &http.Cookie{Name: webSessionCookieName("gw-secret"), Value: webSessionValue("gw-secret")}
	cases := []struct {
		name   string
		method string
		origin string
		cookie bool
		bearer bool
		want   int
	}{
		{name: "same-origin cookie write", method: http.MethodPost, origin: "http://gateway.test", cookie: true, want: http.StatusNoContent},
		{name: "cookie write without origin", method: http.MethodPut, cookie: true, want: http.StatusNoContent},
		{name: "other-port cookie write", method: http.MethodPost, origin: "http://gateway.test:3000", cookie: true, want: http.StatusForbidden},
		{name: "opaque origin cookie write", method: http.MethodDelete, origin: "null", cookie: true, want: http.StatusForbidden},
		{name: "cross-origin cookie read", method: http.MethodGet, origin: "http://gateway.test:3000", cookie: true, want: http.StatusNoContent},
		{name: "cross-origin bearer write", method: http.MethodPost, origin: "http://elsewhere.test", bearer: true, want: http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://gateway.test/api/resources", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.cookie {
				req.AddCookie(cookie)
			}
			if tc.bearer {
				req.Header.Set("Authorization", "Bearer gw-secret")
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

func TestControlPlaneHTTPMiddlewareIgnoresQueryToken(t *testing.T) {
	env := tokenAuthEnv("gw-secret")
	handler := ControlPlaneHTTPMiddleware(env, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/resources?token=gw-secret", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: credentials must not travel in the query string", rr.Code)
	}
}

// TestHandleChatWSRefusesWithoutAToken pins that the WebSocket handshake and
// the HTTP middleware apply the same rule: a gateway with no token has no
// authentication to offer, so it refuses rather than running open (plan 206).
func TestHandleChatWSRefusesWithoutAToken(t *testing.T) {
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	s := &Server{
		Home:     home,
		Sessions: state.NewSessionStore(db, "main"),
		Env:      tokenAuthEnv(""),
	}
	server := httptest.NewServer(http.HandlerFunc(s.HandleChatWS))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		conn.Close()
		t.Fatal("a gateway with no token must not accept an unauthenticated socket")
	}
	require.NotNil(t, resp)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// TestHandleChatWSRejectsCrossOriginHandshake pins the default origin check:
// a valid session cookie does not authorize a page on another origin to open
// the socket.
func TestHandleChatWSRejectsCrossOriginHandshake(t *testing.T) {
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	s := &Server{
		Home:     home,
		Sessions: state.NewSessionStore(db, "main"),
		Env:      tokenAuthEnv("gw-secret"),
	}
	server := httptest.NewServer(http.HandlerFunc(s.HandleChatWS))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	header := http.Header{}
	header.Set("Origin", "http://evil.example")
	header.Set("Cookie", webSessionCookieName("gw-secret")+"="+webSessionValue("gw-secret"))
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err == nil {
		conn.Close()
		t.Fatal("cross-origin handshake must be refused")
	}
	require.NotNil(t, resp)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func webSessionTestServer(token string) (*Server, http.HandlerFunc) {
	s := &Server{Env: tokenAuthEnv(token)}
	return s, s.handleWebSessionCreate
}

func TestWebSessionCreateSetsCookieForValidToken(t *testing.T) {
	_, handler := webSessionTestServer("gw-secret")

	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"token":"gw-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	handler(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("Set-Cookie count = %d, want 1", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != webSessionCookieName("gw-secret") {
		t.Fatalf("cookie name = %q", cookie.Name)
	}
	if cookie.Value != webSessionValue("gw-secret") {
		t.Fatalf("cookie value = %q", cookie.Value)
	}
	for _, check := range []struct{ attr, want string }{
		{"Path", "/"},
		{"Max-Age", "2592000"},
	} {
		if got := cookie.String(); !strings.Contains(got, check.attr+"="+check.want) {
			t.Fatalf("cookie %q missing %s=%s", got, check.attr, check.want)
		}
	}
	raw := cookie.String()
	if !strings.Contains(raw, "HttpOnly") {
		t.Fatalf("cookie %q must be HttpOnly", raw)
	}
	if !strings.Contains(raw, "SameSite=Strict") {
		t.Fatalf("cookie %q must be SameSite=Strict", raw)
	}
	if strings.Contains(raw, "Secure") {
		t.Fatalf("plain-HTTP sign-in cookie %q must not be Secure", raw)
	}
}

func TestWebSessionCreateMarksCookieSecureBehindHTTPS(t *testing.T) {
	_, handler := webSessionTestServer("gw-secret")

	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"token":"gw-secret"}`))
	req.Header.Set("X-Forwarded-Proto", "https")
	rr := httptest.NewRecorder()
	handler(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("cookie behind https must be Secure, got %#v", cookies)
	}
}

func TestWebSessionCreateRejectsWrongToken(t *testing.T) {
	_, handler := webSessionTestServer("gw-secret")

	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"token":"not-the-token"}`))
	rr := httptest.NewRecorder()
	handler(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
	if body := rr.Body.String(); body != `{"error":"invalid gateway token"}` {
		t.Fatalf("body = %q", body)
	}
	if len(rr.Result().Cookies()) != 0 {
		t.Fatal("rejected sign-in must not set a cookie")
	}
}

func TestWebSessionCreateRejectsOversizedBody(t *testing.T) {
	_, handler := webSessionTestServer("gw-secret")

	big := fmt.Sprintf(`{"token":"%s"}`, strings.Repeat("a", 8192))
	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(big))
	rr := httptest.NewRecorder()
	handler(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rr.Code)
	}
	if body := strings.TrimSpace(rr.Body.String()); body != "request body too large" {
		t.Fatalf("body = %q, want %q", body, "request body too large")
	}
}

// TestWebSessionRoutesThroughFullChain walks ServeHTTPChain: the sign-in POST
// itself must pass the middleware without credentials, the probe GET must
// still require them, and a session cookie must satisfy them.
func TestWebSessionRoutesThroughFullChain(t *testing.T) {
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/session":
			s.handleWebSessionCreate(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/auth/session":
			s.handleWebSessionProbe(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	require.NoError(t, err)

	// Sign-in without credentials reaches the handler.
	req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"token":"gw-secret"}`))
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("sign-in status = %d, want 204", rr.Code)
	}

	// The probe without credentials is rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("probe status = %d, want 401", rr.Code)
	}

	// With the cookie the probe answers that the caller is signed in.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	req.AddCookie(&http.Cookie{Name: webSessionCookieName("gw-secret"), Value: webSessionValue("gw-secret")})
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("probe status = %d, want 200", rr.Code)
	}
	if body := rr.Body.String(); body != `{"authenticated":true}` {
		t.Fatalf("probe body = %q", body)
	}
}

// The owner's page is never throttled: one load of it is more requests than
// the burst allowed to strangers, so a few reloads used to earn the signed-in
// owner a 429. Requests without the credentials are still held to the limit.
func TestRateLimitHoldsStrangersNotTheSignedInOwner(t *testing.T) {
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	require.NoError(t, err)
	send := func(withCookie bool) int {
		req := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
		req.RemoteAddr = "203.0.113.7:5555"
		if withCookie {
			req.AddCookie(&http.Cookie{Name: webSessionCookieName("gw-secret"), Value: webSessionValue("gw-secret")})
		}
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		return rr.Code
	}
	for i := 0; i < 400; i++ {
		if code := send(true); code != http.StatusOK {
			t.Fatalf("signed-in request %d answered %d", i, code)
		}
	}
	limited := false
	for i := 0; i < 400 && !limited; i++ {
		limited = send(false) == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("requests without credentials were never limited")
	}
}

// A direct caller cannot buy itself a fresh rate-limit bucket by inventing a
// new X-Forwarded-For on every request: with no trusted proxies configured the
// limiter keys on the TCP peer, so a stranger rotating the header is still
// held to one bucket and starts seeing 429 within its burst.
func TestRateLimitCannotBeAvoidedByForgingForwardedFor(t *testing.T) {
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	require.NoError(t, err)
	limited := false
	for i := 0; i < 400; i++ {
		// A non-API GET passes the control plane anonymously, so an allowed
		// request reaches the inner handler and answers 200; only the limiter
		// can turn one away.
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.RemoteAddr = "203.0.113.7:5555"
		// A distinct first entry every time: the old ClientIP keyed the
		// limiter on it, giving each request a bucket of its own.
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.%d.%d", i/256, i%256))
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		if rr.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d answered %d, want 200 or 429", i, rr.Code)
		}
	}
	if !limited {
		t.Fatal("400 requests from one peer, each with a fresh X-Forwarded-For, were never limited")
	}
}

// TestRateLimitUsesForwardedForOnlyFromTrustedProxy pins what a configured
// trusted proxy buys and what it does not: a caller that is not the proxy
// shares its TCP peer's bucket however it writes X-Forwarded-For, while a
// trusted proxy's clients each get the bucket their forwarded address names —
// and a trusted proxy's own request without the header stays on its peer's
// bucket.
func TestRateLimitUsesForwardedForOnlyFromTrustedProxy(t *testing.T) {
	newChain := func(t *testing.T, trustedProxies []string, reached *int) http.Handler {
		t.Helper()
		s := &Server{Env: tokenAuthEnvWithTrustedProxies("gw-secret", trustedProxies)}
		chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			(*reached)++
			w.WriteHeader(http.StatusOK)
		}))
		require.NoError(t, err)
		return chain
	}
	send := func(chain http.Handler, remote, forwardedFor string) int {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.RemoteAddr = remote
		if forwardedFor != "" {
			req.Header.Set("X-Forwarded-For", forwardedFor)
		}
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		return rec.Code
	}
	// untilLimited sends up to 400 requests with the header header(i) names
	// and returns as soon as one is answered 429.
	untilLimited := func(t *testing.T, chain http.Handler, remote string, header func(i int) string) {
		t.Helper()
		for i := 0; i < 400; i++ {
			if send(chain, remote, header(i)) == http.StatusTooManyRequests {
				return
			}
		}
		t.Fatalf("requests from %s were never limited in 400 tries", remote)
	}

	// A caller that is not a trusted proxy gains nothing from the header: the
	// bucket is the TCP peer's however the first entry changes.
	t.Run("forwarded for from an untrusted peer shares the peer bucket", func(t *testing.T) {
		reached := 0
		chain := newChain(t, []string{"10.0.0.1"}, &reached)
		untilLimited(t, chain, "203.0.113.7:5555", func(i int) string {
			return fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		})
	})

	// A trusted proxy's clients are bucketed by the address it names: after
	// one client has spent its bucket, a second client's very first request is
	// admitted and reaches the handler.
	t.Run("trusted proxy clients have their own buckets", func(t *testing.T) {
		reached := 0
		chain := newChain(t, []string{"10.0.0.1"}, &reached)
		untilLimited(t, chain, "10.0.0.1:5555", func(int) string { return "198.51.100.10" })
		before := reached
		if code := send(chain, "10.0.0.1:5555", "198.51.100.11"); code != http.StatusOK {
			t.Fatalf("the next client's first request answered %d, want 200 from its own bucket", code)
		}
		if reached != before+1 {
			t.Fatalf("the next client's request did not reach the handler (reached %d, want %d)", reached, before+1)
		}
	})

	// Without a forwarded entry a trusted proxy's own request is bucketed as
	// the peer, not as the empty string: a client the proxy names afterwards
	// still gets a fresh bucket.
	t.Run("trusted proxy without forwarded for uses the peer bucket", func(t *testing.T) {
		reached := 0
		chain := newChain(t, []string{"10.0.0.1"}, &reached)
		untilLimited(t, chain, "10.0.0.1:5555", func(int) string { return "" })
		before := reached
		if code := send(chain, "10.0.0.1:5555", "198.51.100.20"); code != http.StatusOK {
			t.Fatalf("first request naming a client answered %d, want 200 from a bucket of its own", code)
		}
		if reached != before+1 {
			t.Fatalf("the named client's request did not reach the handler (reached %d, want %d)", reached, before+1)
		}
	})
}

// The access log the chain installs attributes a request through the same
// resolver the limiter uses: a trusted proxy's forwarded entry is logged, and
// a header a direct caller wrote is not.
func TestServeHTTPChainAccessLogTrustsForwardedForOnlyFromTrustedProxy(t *testing.T) {
	logs := captureDefaultSlogAt(t, slog.LevelDebug)
	s := &Server{Env: tokenAuthEnvWithTrustedProxies("gw-secret", []string{"10.0.0.1"})}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	require.NoError(t, err)

	serve := func(target, remote, forwardedFor string) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = remote
		req.Header.Set("X-Forwarded-For", forwardedFor)
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	// The trusted proxy's request is attributed to the forwarded address; the
	// direct caller's to its own peer, the header ignored.
	serve("/login", "10.0.0.1:5555", "198.51.100.7, 10.0.0.1")
	serve("/index.html", "203.0.113.9:5555", "198.51.100.7")

	want := map[string]string{"/login": "198.51.100.7", "/index.html": "203.0.113.9"}
	got := map[string]string{}
	for _, line := range strings.Split(logs.String(), "\n") {
		if !strings.Contains(line, "msg=request") {
			continue
		}
		var path, remote string
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "path="); ok {
				path = v
			}
			if v, ok := strings.CutPrefix(field, "remote="); ok {
				remote = v
			}
		}
		got[path] = remote
	}
	for path, remote := range want {
		if got[path] != remote {
			t.Errorf("logged remote for %s = %q, want %q\n%s", path, got[path], remote, logs.String())
		}
	}
}

// The sign-in rejection log attributes the attempt through the same resolver
// the chain stored on the server: the refused request's remote is the trusted
// proxy's forwarded entry, and for a direct caller it is the peer.
func TestGatewaySignInRejectionLogsTrustedProxyRemote(t *testing.T) {
	tests := []struct {
		name   string
		remote string
		want   string
	}{
		{name: "trusted proxy names the client", remote: "10.0.0.1:5555", want: "198.51.100.7"},
		{name: "direct caller cannot name itself", remote: "203.0.113.9:5555", want: "203.0.113.9"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDefaultSlogAt(t, slog.LevelWarn)
			s := &Server{Env: tokenAuthEnvWithTrustedProxies("gw-secret", []string{"10.0.0.1"})}
			chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(s.handleWebSessionCreate))
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"token":"wrong-token"}`))
			req.RemoteAddr = tc.remote
			req.Header.Set("X-Forwarded-For", "198.51.100.7, 10.0.0.1")
			rec := httptest.NewRecorder()
			chain.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code)

			// The resolver the chain stored is the one the rejection log used.
			require.Equal(t, tc.want, s.clientIP.ClientIP(req))
			var logged string
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "gateway web sign-in rejected") {
					logged = line
					break
				}
			}
			require.NotEmpty(t, logged, "no sign-in rejection was logged:\n%s", logs.String())
			require.Contains(t, logged, "remote="+tc.want)
		})
	}
}

// The middleware is the outermost layer of the chain the gateway serves, so
// the websocket branch and the rate limiter's own rejections are reported
// like any other request. What is under test here is the shared
// telemetry.AccessLogMiddleware, through the chain that installs it.
func TestServeHTTPChainLogsEveryRequest(t *testing.T) {
	// DEBUG keeps the successful reads, which the access log reports there so
	// a page full of GETs cannot bury the records that matter.
	logs := captureDefaultSlogAt(t, slog.LevelDebug)
	chain, err := ServeHTTPChain(nil, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	require.NoError(t, err)

	forged := 0
	serve := func(target string) *httptest.ResponseRecorder {
		forged++
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "203.0.113.7:41234"
		// A fresh caller-written header on every request: with no trusted
		// proxy configured (nil env, nil server) it must neither name the
		// caller in the log nor buy a rate-limit bucket of its own.
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.%d.%d", forged/256, forged%256))
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		return rec
	}

	if rec := serve("/api/runs"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 from the inner handler", rec.Code)
	}
	// The websocket path is served by the chain itself, before the router.
	if rec := serve("/ws/chat"); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want the chain's own 404 without a server", rec.Code)
	}
	// The limiter bounds requests that carry no credentials; the access log
	// still reports them, which is the point of sitting outermost.
	var limited bool
	for i := 0; i < 300 && !limited; i++ {
		if serve("/login").Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("the limiter never rejected a request, so the 429 path was not exercised")
	}

	byPath := map[string]string{}
	remotes := map[string]string{}
	for _, line := range strings.Split(logs.String(), "\n") {
		if !strings.Contains(line, "msg=request") {
			continue
		}
		var path, status, remote string
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "path="); ok {
				path = v
			}
			if v, ok := strings.CutPrefix(field, "status="); ok {
				status = v
			}
			if v, ok := strings.CutPrefix(field, "remote="); ok {
				remote = v
			}
		}
		byPath[path] = status
		remotes[path] = remote
	}
	for path, want := range map[string]string{"/api/runs": "200", "/ws/chat": "404", "/login": "429"} {
		if got := byPath[path]; got != want {
			t.Errorf("logged status for %s = %q, want %q", path, got, want)
		}
		if got := remotes[path]; got != "203.0.113.7" {
			t.Errorf("logged remote for %s = %q, want the TCP peer with the forged X-Forwarded-For ignored", path, got)
		}
	}
}

// An invalid gateway.trusted_proxies entry stops the chain from being built:
// the handler is nil and the error names the entry's slot, so the gateway fails
// before it listens instead of serving with a trust set it could not parse.
func TestServeHTTPChainRejectsInvalidTrustedProxy(t *testing.T) {
	s := &Server{Env: tokenAuthEnvWithTrustedProxies("gw-secret", []string{"127.0.0.1", "not-an-ip"})}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(http.NotFound))
	require.Error(t, err)
	require.Nil(t, chain)
	require.Contains(t, err.Error(), "gateway.trusted_proxies[1]")
}

// newReplicaTestServer builds one gateway replica over a state database: its own
// owner identity and lease, the shared stores, the token its peers authenticate
// with, and the address they reach it at. Two of them over one database are what
// plan 213's forwarding is about.
func newReplicaTestServer(t *testing.T, db *sql.DB, home, owner, token, internalAddr string) *Server {
	t.Helper()
	ctx := context.Background()
	sessions := state.NewSessionStore(db, "main")
	store := &state.RunStore{DB: db, Owner: owner}
	stop, err := store.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stop)
	require.NoError(t, store.RegisterReplica(ctx, state.RunOwnerKindGateway, internalAddr, "host-"+owner))
	cfg := &appcfg.Root{}
	cfg.Gateway.Auth.Token = token
	env := (&process.Environment{
		Root: home,
		SQL:  db,
		Deps: &run.Deps{Home: home, SessionStore: sessions, RunRT: store},
	}).WithDepsConfig(cfg)
	return &Server{
		Home: home, Sessions: sessions, RunRT: store,
		Actions: &state.ActionService{DB: db}, Env: env,
	}
}

// TestInternalEndpointsRequireTheTokenAndARegisteredReplica pins both halves of
// the peer authentication (plan 213 §3.2): the shared gateway token, and a source
// address that is a registered replica's. Neither alone opens the endpoint, and a
// browser's session cookie — the credential the web pages have — is not a peer
// credential at all.
func TestInternalEndpointsRequireTheTokenAndARegisteredReplica(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	s := newReplicaTestServer(t, db, home, "gateway-self", "gw-secret", "http://10.9.9.9:8787")
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(http.NotFound))
	require.NoError(t, err)

	send := func(auth, remote, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, internalRunOpPath, strings.NewReader(body))
		req.RemoteAddr = remote
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		return rec
	}
	const op = `{"op":"run_cancel","run_id":"run-1"}`

	require.Equal(t, http.StatusUnauthorized, send("", "10.9.9.9:5000", op).Code,
		"no credentials must not open a peer endpoint")
	require.Equal(t, http.StatusUnauthorized, send("Bearer gw-secret", "10.9.9.8:5000", op).Code,
		"the token from a host that registered nothing must not open it")
	require.NotEqual(t, http.StatusUnauthorized, send("Bearer gw-secret", "10.9.9.9:5000", op).Code,
		"the token from a registered replica must reach the operation")

	// The browser's own credential: valid, and still not a peer's.
	cookieReq := httptest.NewRequest(http.MethodPost, internalRunOpPath, strings.NewReader(op))
	cookieReq.RemoteAddr = "10.9.9.9:5000"
	cookieReq.AddCookie(&http.Cookie{Name: webSessionCookieName("gw-secret"), Value: webSessionValue("gw-secret")})
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, cookieReq)
	require.Equal(t, http.StatusUnauthorized, rec.Code, "a session cookie must never open a peer endpoint")
}

// TestInternalSourceAcceptsARegisteredHostname pins the form the tested
// multi-replica deployment registers (plan 226): a compose service name, not an
// IP literal. The address compared is still the one a live replica wrote down —
// its row is resolved, never the caller's name — so the check keeps its promise
// that the caller cannot talk its way in.
func TestInternalSourceAcceptsARegisteredHostname(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	s := newReplicaTestServer(t, db, home, "gateway-self", "gw-secret", "http://localhost:6060")
	require.True(t, s.internalSourceRegistered(ctx, "127.0.0.1:6060"),
		"a registered hostname that resolves to the caller is a registered replica")
	require.False(t, s.internalSourceRegistered(ctx, "10.10.10.10:6060"),
		"an address no replica registered is still refused")

	// A row that does not resolve is a row that does not match: it must not fail
	// the check for the rows that do.
	broken := &state.RunStore{DB: db, Owner: "gateway-broken"}
	stop, err := broken.HoldOwnerLease(ctx)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, broken.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://replica-does-not-resolve.invalid:6060", "host-broken"))
	require.True(t, s.internalSourceRegistered(ctx, "127.0.0.1:6060"),
		"one unresolvable registered row must not fail the whole check")
}

// TestInternalRunOpRefusesAnUnknownOperation pins that the forwarded operation
// is a name from the table, not an arbitrary call: the peer runs the handler the
// table names and nothing else.
func TestInternalRunOpRefusesAnUnknownOperation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	defer db.Close()

	s := newReplicaTestServer(t, db, home, "gateway-self", "gw-secret", "http://10.9.9.9:8787")
	req := httptest.NewRequest(http.MethodPost, internalRunOpPath, strings.NewReader(`{"op":"delete_everything"}`))
	rec := httptest.NewRecorder()
	s.handleInternalRunOp(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// The endpoint serves POST only, like every operation it carries.
	getRec := httptest.NewRecorder()
	s.handleInternalRunOp(getRec, httptest.NewRequest(http.MethodGet, internalRunOpPath, nil))
	require.Equal(t, http.StatusMethodNotAllowed, getRec.Code)
}

// newInternalWSTestServer serves the peer socket for the confinement tests.
func newInternalWSTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := newReplicaTestServer(t, db, home, "gateway-self", "gw-secret", "http://10.9.9.9:8787")
	require.NoError(t, s.Sessions.Ensure(ctx, "sid", "sid"))
	require.NoError(t, s.Sessions.Ensure(ctx, "other", "other"))
	server := httptest.NewServer(http.HandlerFunc(s.handleInternalChatWS))
	t.Cleanup(server.Close)
	return s, "ws" + strings.TrimPrefix(server.URL, "http") + internalWSPath + "?session=sid"
}

// TestInternalChatWSServesOnlyItsOwnSession pins what a relayed socket may do
// (plan 213 §3.2): it binds the conversation it was opened for, and neither
// starts a run of its own nor reaches a second conversation.
func TestInternalChatWSServesOnlyItsOwnSession(t *testing.T) {
	_, wsURL := newInternalWSTestServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	send := func(m wsClientMsg) wsServerMsg {
		t.Helper()
		require.NoError(t, conn.WriteJSON(m))
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		for {
			var got wsServerMsg
			require.NoError(t, conn.ReadJSON(&got))
			if got.Op == "session_bound" || got.Op == "run_error" {
				return got
			}
		}
	}

	refused := send(wsClientMsg{Op: "start_run", RequestID: "r1", SessionID: "sid", Message: wsClientMessage{Content: "hello"}})
	require.Equal(t, "run_error", refused.Op)
	require.Equal(t, "internal_scope", refused.Message)

	foreign := send(wsClientMsg{Op: "bind_session", RequestID: "r2", SessionID: "other"})
	require.Equal(t, "run_error", foreign.Op)
	require.Equal(t, "internal_scope", foreign.Message)

	bound := send(wsClientMsg{Op: "bind_session", RequestID: "r3"})
	require.Equal(t, "session_bound", bound.Op)
	require.Equal(t, "sid", bound.SessionID)
}

// TestAdminShutdownRequiresControlPlaneAuth pins the auth on the stop
// endpoint: the path is not in the exemption table, so the full chain answers
// 401 without credentials and only lets the gateway token through.
func TestAdminShutdownRequiresControlPlaneAuth(t *testing.T) {
	require.False(t, appcfg.GatewayControlPlaneAuthExemptPath("/admin/shutdown", nil))

	reached := 0
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/admin/shutdown" {
			reached++
			w.WriteHeader(http.StatusAccepted)
			return
		}
		http.NotFound(w, r)
	}))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/admin/shutdown", nil)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("without credentials: status = %d, want 401", rr.Code)
	}
	if reached != 0 {
		t.Fatal("an unauthenticated /admin/shutdown reached the handler")
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/shutdown", nil)
	req.Header.Set("Authorization", "Bearer gw-secret")
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code == http.StatusUnauthorized {
		t.Fatalf("with the gateway token: status = %d, want the handler's answer", rr.Code)
	}
	if reached != 1 {
		t.Fatalf("authenticated POST /admin/shutdown reached the handler %d times, want 1", reached)
	}
}

func TestControlPlaneSecurityHeadersOnServeHTTPChain(t *testing.T) {
	s := &Server{Env: tokenAuthEnv("gw-secret")}
	s.StaticFS = fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>ui</title>")},
		"assets/app-HASH.js": {Data: []byte("console.log('hashed asset');\n")},
	}
	srv := NewRestServer("")
	s.attachStaticUI(srv)
	chain, err := ServeHTTPChain(s.Env, s, srv.Handler)
	require.NoError(t, err)

	imgSrcDirective := func(csp string) string {
		for _, part := range strings.Split(csp, ";") {
			d := strings.TrimSpace(part)
			if strings.HasPrefix(d, "img-src ") {
				return strings.TrimSpace(strings.TrimPrefix(d, "img-src "))
			}
		}
		return ""
	}

	assertDeny := func(method, target string, auth bool, wantCode int) {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer gw-secret")
		}
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		require.Equal(t, wantCode, rr.Code, target)
		h := rr.Header()
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), target)
		require.Equal(t, "DENY", h.Get("X-Frame-Options"), target)
		require.Equal(t, "no-referrer", h.Get("Referrer-Policy"), target)
		csp := h.Get("Content-Security-Policy")
		require.Contains(t, csp, "default-src 'self'", target)
		require.Contains(t, csp, "script-src 'self' 'wasm-unsafe-eval'", target)
		require.Contains(t, csp, "img-src 'self' data: blob:;", target)
		require.Equal(t, "'self' data: blob:", imgSrcDirective(csp), target)
		require.NotContains(t, imgSrcDirective(csp), "https:", target)
		require.Contains(t, csp, "frame-ancestors 'none'", target)
		require.Contains(t, csp, "connect-src 'self' ws: wss:", target)
	}

	assertDeny(http.MethodGet, "/", true, http.StatusOK)
	assertDeny(http.MethodGet, "/", false, http.StatusOK)
	assertDeny(http.MethodGet, "/assets/app-HASH.js", true, http.StatusOK)
	assertDeny(http.MethodGet, "/settings", true, http.StatusOK)
	assertDeny(http.MethodPost, "/api/resources", false, http.StatusUnauthorized)
	assertDeny(http.MethodGet, "/api/does-not-exist", true, http.StatusNotFound)
	assertDeny(http.MethodGet, "/ws/chat", false, http.StatusUnauthorized)

	previewURLs := []string{
		"/api/chat/sessions/s1/artifacts/a1/content?disposition=inline",
		"/api/chat/sessions/s1/messages/12/attachments/0?disposition=inline",
		"/api/chat/sessions/s1/artifacts/a1/preview.pdf",
		"/api/files/f1/download?disposition=inline",
	}
	for _, target := range previewURLs {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer gw-secret")
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		require.Equal(t, http.StatusNotFound, rr.Code, target)
		h := rr.Header()
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), target)
		require.Equal(t, "SAMEORIGIN", h.Get("X-Frame-Options"), target)
		require.Equal(t, "no-referrer", h.Get("Referrer-Policy"), target)
		require.Equal(t, "frame-ancestors 'self'", h.Get("Content-Security-Policy"), target)
	}

	negativeURLs := []string{
		"/api/files/f1/download?disposition=attachment",
		"/api/files/f1/download",
		"/api/chat/sessions/s1/artifacts/a1/content",
		"/api/chat/sessions/s1/messages/12/attachments/0?disposition=attachment",
		"/api/files/f1/text?disposition=inline",
		"/api/files/a/b/download?disposition=inline",
		"/api/chat/sessions/s1/messages/12/attachments/0/extra?disposition=inline",
	}
	for _, target := range negativeURLs {
		assertDeny(http.MethodGet, target, true, http.StatusNotFound)
	}
	assertDeny(http.MethodPost, "/api/files/f1/download?disposition=inline", true, http.StatusMethodNotAllowed)
}

func TestControlPlaneAuthFailureLogsOnlyScheme(t *testing.T) {
	runCase := func(name, headerKey, headerVal, secret, wantScheme string) {
		t.Run(name, func(t *testing.T) {
			// captureDefaultSlogAt swaps the process-global slog default with a
			// non-thread-safe bytes.Buffer: never call t.Parallel here or in subtests.
			logs := captureDefaultSlogAt(t, slog.LevelInfo)
			s := &Server{Env: tokenAuthEnv("gw-secret")}
			chain, err := ServeHTTPChain(s.Env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/resources", nil)
			if headerKey != "" {
				req.Header.Set(headerKey, headerVal)
			}
			rr := httptest.NewRecorder()
			chain.ServeHTTP(rr, req)
			require.Equal(t, http.StatusUnauthorized, rr.Code)

			out := logs.String()
			if headerVal != "" {
				require.NotContains(t, out, headerVal)
			}
			if secret != "" {
				require.NotContains(t, out, secret)
			}
			require.NotContains(t, out, "auth=")
			require.Contains(t, out, "gateway control plane auth failed")
			require.Contains(t, out, "auth_scheme="+wantScheme)
		})
	}

	runCase("bearer", "Authorization", "Bearer wrong-bearer-token-7788", "wrong-bearer-token-7788", "bearer")
	runCase("other", "Authorization", "raw-token-without-scheme-9922", "raw-token-without-scheme-9922", "other")
	runCase("api-key", "X-API-Key", "wrong-api-key-6633", "wrong-api-key-6633", "api-key")
	runCase("none", "", "", "", "none")
}

func TestHardenControlPlaneResponsesInnerCSPOverride(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox")
		w.WriteHeader(http.StatusOK)
	})
	h := hardenControlPlaneResponses(inner)

	req := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/s1/artifacts/a1/content?disposition=inline", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox"}, rr.Header().Values("Content-Security-Policy"))
	require.Equal(t, "SAMEORIGIN", rr.Header().Get("X-Frame-Options"))
	require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "no-referrer", rr.Header().Get("Referrer-Policy"))
}

package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestOpenclawServeHTTPChainMountAndRateLimitExemption(t *testing.T) {
	boolP := func(b bool) *bool { return &b }
	newEnv := func(enabled bool, wsPath string) *process.Environment {
		env := tokenAuthEnv("gw-secret")
		cfg := *env.Deps.Config()
		cfg.Gateway.OpenclawCompat = boolP(enabled)
		cfg.Gateway.OpenclawPath = wsPath
		env.WithDepsConfig(&cfg)
		return env
	}

	t.Run("switch off gives 404 without upgrade", func(t *testing.T) {
		env := newEnv(false, "")
		s := &Server{Env: env, Home: t.TempDir()}
		chain, err := ServeHTTPChain(env, s, http.NotFoundHandler())
		require.NoError(t, err)
		srv := httptest.NewServer(chain)
		defer srv.Close()

		_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/openclaw", nil)
		require.Error(t, err)
		require.NotNil(t, resp)
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("configured trailing slash path matches exactly", func(t *testing.T) {
		env := newEnv(true, "/chatibsharness2/")
		s := &Server{Env: env, Home: t.TempDir()}
		chain, err := ServeHTTPChain(env, s, http.NotFoundHandler())
		require.NoError(t, err)
		srv := httptest.NewServer(chain)
		defer srv.Close()

		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/chatibsharness2/", nil)
		require.NoError(t, err)
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, raw, err := c.ReadMessage()
		require.NoError(t, err)
		require.Contains(t, string(raw), "connect.challenge")
	})

	t.Run("openclaw ws path exempt from stranger rate limit while others 429", func(t *testing.T) {
		env := newEnv(true, "")
		s := &Server{Env: env, Home: t.TempDir()}
		chain, err := ServeHTTPChain(env, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Non-exempt path without auth headers: when the limiter has budget
			// the control-plane middleware answers 401, and once over budget
			// the limiter answers 429. Either way 429 proves the limiter ran.
			http.NotFound(w, r)
		}))
		require.NoError(t, err)
		srv := httptest.NewServer(chain)
		defer srv.Close()

		got429 := false
		for i := 0; i < 260; i++ {
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/no-such-endpoint", strings.NewReader("{}"))
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				got429 = true
				break
			}
		}
		require.True(t, got429, "expected non-exempt unauthenticated burst to be rate limited")

		// 160 rapid WS upgrades on /ws/openclaw from the same loopback IP with
		// no header token: none may return HTTP 429 (token is in connect frame).
		for i := 0; i < 160; i++ {
			c, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/openclaw", nil)
			require.NoError(t, err, "ws dial #%d got HTTP status %v", i, statusOfResp(resp))
			require.NotNil(t, resp)
			require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
			_ = c.Close()
		}
	})
}

func statusOfResp(r *http.Response) int {
	if r == nil {
		return 0
	}
	return r.StatusCode
}

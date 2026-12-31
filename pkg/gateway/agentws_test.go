package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestAgentWSServeHTTPChainMountAndRateLimitExemption(t *testing.T) {
	boolP := func(b bool) *bool { return &b }
	newEnv := func(enabled bool, wsPath string) *process.Environment {
		env := tokenAuthEnv("gw-secret")
		cfg := *env.Deps.Config()
		cfg.Gateway.AgentWSEnabled = boolP(enabled)
		cfg.Gateway.AgentWSPath = wsPath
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

		_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/agent", nil)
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

	t.Run("agentWS ws path exempt from stranger rate limit while others 429", func(t *testing.T) {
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

		// 160 rapid WS upgrades on /ws/agentWS from the same loopback IP with
		// no header token: none may return HTTP 429 (token is in connect frame).
		for i := 0; i < 160; i++ {
			c, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/agent", nil)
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

type agentwsTestExec func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error)

func (f agentwsTestExec) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	if started != nil {
		started(req.ExistingRunID)
	}
	return f(ctx, req)
}

func dialAgentWSChain(t *testing.T, httpURL string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http") + "/ws/agent"
	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err := c.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(raw), "connect.challenge")
	require.NoError(t, c.WriteJSON(map[string]any{
		"type": "req", "id": "c1", "method": "connect",
		"params": map[string]any{
			"minProtocol": 4, "maxProtocol": 4,
			"client": map[string]any{"id": "java-test", "version": "1", "platform": "java", "mode": "backend"},
			"role":   "operator", "caps": []string{"tool-events"},
			"auth": map[string]any{"token": "gw-secret"},
		},
	}))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err = c.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(raw), "hello-ok")
	return c
}

func TestAgentWSCrossReplicaAbortForwardedToRunOwner(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "shared-cross.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	boolT := true
	cfg := &appcfg.Root{Gateway: appcfg.Gateway{
		AgentWSEnabled: &boolT,
		Auth:           appcfg.GatewayAuth{Token: "gw-secret"},
	}}
	rsA := &state.RunStore{DB: db, Owner: "gw-a"}
	rsB := &state.RunStore{DB: db, Owner: "gw-b"}
	stopA, err := rsA.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stopA)
	stopB, err := rsB.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stopB)

	newEnv := func(rs *state.RunStore) *process.Environment {
		d := &run.Deps{Home: home, AgentName: "main", SessionStore: state.NewSessionStore(db, "main"), RunRT: rs}
		d.SetConfig(cfg)
		return &process.Environment{Deps: d, Root: home, SQL: db, Control: run.NewController()}
	}
	envA, envB := newEnv(rsA), newEnv(rsB)

	runStarted := make(chan struct{})
	execA := agentwsTestExec(func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		close(runStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	execB := agentwsTestExec(func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		return &agent.Result{}, nil
	})
	sA := &Server{
		Home: home, Env: envA, RunRT: rsA, Sessions: state.NewSessionStore(db, "main"),
		Core: turn.New(turn.WithRunExecutor(execA)),
	}
	sB := &Server{
		Home: home, Env: envB, RunRT: rsB, Sessions: state.NewSessionStore(db, "main"),
		Core: turn.New(turn.WithRunExecutor(execB)),
	}

	chainA, err := ServeHTTPChain(envA, sA, http.NotFoundHandler())
	require.NoError(t, err)
	chainB, err := ServeHTTPChain(envB, sB, http.NotFoundHandler())
	require.NoError(t, err)
	srvA := httptest.NewServer(chainA)
	defer srvA.Close()
	srvB := httptest.NewServer(chainB)
	defer srvB.Close()

	require.NoError(t, rsA.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://"+strings.TrimPrefix(srvA.URL, "http://"), "host-a"))
	require.NoError(t, rsB.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://"+strings.TrimPrefix(srvB.URL, "http://"), "host-b"))

	// Run starts on replica A.
	connA := dialAgentWSChain(t, srvA.URL)
	sessionKey := "agent:main:app:20261231-200000"
	runKey := "gateway-ws-round-cross-abort-1"
	require.NoError(t, connA.WriteJSON(map[string]any{
		"type": "req", "id": "a-run", "method": "agent",
		"params": map[string]any{
			"message": "long task", "sessionKey": sessionKey, "createSessionIfMissing": true,
			"idempotencyKey": runKey, "timeout": 30,
		},
	}))
	select {
	case <-runStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("run on A never started")
	}

	// chat.abort lands on replica B -> must forward to A via internal run-op.
	connB := dialAgentWSChain(t, srvB.URL)
	require.NoError(t, connB.WriteJSON(map[string]any{
		"type": "req", "id": "b-abort", "method": "chat.abort",
		"params": map[string]any{"sessionKey": sessionKey, "runId": runKey},
	}))
	_ = connB.SetReadDeadline(time.Now().Add(8 * time.Second))
	abortOK := false
	for i := 0; i < 10; i++ {
		_, raw, rerr := connB.ReadMessage()
		require.NoError(t, rerr)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		if m["id"] == "b-abort" {
			require.Equal(t, true, m["ok"], "chat.abort on B should be ok:true after forwarding")
			abortOK = true
			break
		}
	}
	require.True(t, abortOK, "no chat.abort ack from B")

	// A's run socket receives aborted lifecycle end AND terminal res after it.
	_ = connA.SetReadDeadline(time.Now().Add(8 * time.Second))
	var aFrames []map[string]any
	for i := 0; i < 100; i++ {
		_, raw, rerr := connA.ReadMessage()
		require.NoError(t, rerr)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		aFrames = append(aFrames, m)
		if m["type"] == "res" && m["id"] == "a-run" {
			p, _ := m["payload"].(map[string]any)
			if p != nil && p["status"] != "accepted" {
				break
			}
			if m["ok"] == false {
				t.Fatalf("unexpected error res on A: %v", m)
			}
		}
	}
	require.NotEmpty(t, aFrames)
	lastEvEnd := -1
	var lastEvData map[string]any
	for i, m := range aFrames {
		if m["type"] == "event" && m["event"] == "agent" {
			p := m["payload"].(map[string]any)
			if d, ok := p["data"].(map[string]any); ok {
				if d["phase"] == "end" || d["phase"] == "error" {
					lastEvEnd = i
					lastEvData = d
				}
			}
		}
	}
	lastRes := aFrames[len(aFrames)-1]
	require.Equal(t, "res", lastRes["type"])
	require.Equal(t, true, lastRes["ok"])
	require.Greater(t, lastEvEnd, -1, "expected lifecycle end/error frame before terminal res")
	require.Greater(t, len(aFrames)-1, lastEvEnd)
	require.Equal(t, "end", lastEvData["phase"])
	require.Equal(t, true, lastEvData["aborted"])
}

func TestAgentWSFSChainCustomTrailingSlashPrefixRoundTrip(t *testing.T) {
	home := t.TempDir()
	boolT := true
	cfg := &appcfg.Root{Gateway: appcfg.Gateway{
		AgentWSEnabled: &boolT, AgentWSPath: "/chatibsharness2/",
		Auth: appcfg.GatewayAuth{Token: "gw-secret"},
	}}
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: nil}).WithDepsConfig(cfg)
	s := &Server{Home: home, Env: env}
	chain, err := ServeHTTPChain(env, s, http.NotFoundHandler())
	require.NoError(t, err)
	srv := httptest.NewServer(chain)
	defer srv.Close()

	// Anonymous request 401, never control-plane HTML 401.
	anon, err := http.Post(srv.URL+"/chatibsharness2/api/workspace/fs/upload?agentId=main&path=a.txt", "application/octet-stream", strings.NewReader("x"))
	require.NoError(t, err)
	_ = anon.Body.Close()
	require.Equal(t, http.StatusUnauthorized, anon.StatusCode)

	// Authenticated upload via custom trailing-slash prefix URL.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/chatibsharness2/api/workspace/fs/upload?agentId=main&path=sub/a.txt", strings.NewReader("chain-payload"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer gw-secret")
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	dlReq, err := http.NewRequest(http.MethodGet, srv.URL+"/chatibsharness2/api/workspace/fs/download?agentId=main&path=sub/a.txt", nil)
	require.NoError(t, err)
	dlReq.Header.Set("Authorization", "Bearer gw-secret")
	dl, err := http.DefaultClient.Do(dlReq)
	require.NoError(t, err)
	defer dl.Body.Close()
	require.Equal(t, http.StatusOK, dl.StatusCode)
	buf := new(strings.Builder)
	_, err = io.Copy(buf, dl.Body)
	require.NoError(t, err)
	require.Equal(t, "chain-payload", buf.String())
	require.FileExists(t, filepath.Join(home, "workspace", "sub", "a.txt"))

	// Switch off -> 404 no upgrade/serve.
	offCfg := *cfg
	off := false
	offCfg.Gateway.AgentWSEnabled = &off
	env.WithDepsConfig(&offCfg)
	chain2, err := ServeHTTPChain(env, s, http.NotFoundHandler())
	require.NoError(t, err)
	srv2 := httptest.NewServer(chain2)
	defer srv2.Close()
	req2, _ := http.NewRequest(http.MethodGet, srv2.URL+"/chatibsharness2/api/workspace/fs/download?agentId=main&path=sub/a.txt", nil)
	req2.Header.Set("Authorization", "Bearer gw-secret")
	r2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	_ = r2.Body.Close()
	require.Equal(t, http.StatusNotFound, r2.StatusCode)
}

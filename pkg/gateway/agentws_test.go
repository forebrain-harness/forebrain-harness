package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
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

func TestAgentWSCrossReplicaCompactForwardedToSessionOwner(t *testing.T) {
	ctx := context.Background()
	// Fake summary LLM server.
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "c1", "object": "chat.completion", "created": 1, "model": "gpt-test",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "REMOTE_COMPACT_SUMMARY"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	defer llmSrv.Close()

	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "compact-cross.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	boolT := true
	cfg := &appcfg.Root{Gateway: appcfg.Gateway{
		AgentWSEnabled: &boolT,
		Auth:           appcfg.GatewayAuth{Token: "gw-secret"},
	}}
	cfg.LLMModels = []appcfg.LLMModelConfig{{
		ID: "m1", Provider: "openai", Model: "gpt-test", APIKey: "k",
		BaseURL: llmSrv.URL + "/v1", APIPath: "/chat/completions", Params: appcfg.LLMRequestParams(`{"stream":false}`),
	}}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {Primary: true, DefaultModel: "m1"}}

	rsA := &state.RunStore{DB: db, Owner: "gw-ca"}
	rsB := &state.RunStore{DB: db, Owner: "gw-cb"}
	stopA, err := rsA.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stopA)
	stopB, err := rsB.HoldOwnerLease(ctx)
	require.NoError(t, err)
	t.Cleanup(stopB)

	ssMain := state.NewSessionStore(db, "main")
	sid := "agent:main:app:20261231-230000"
	require.NoError(t, ssMain.Ensure(ctx, sid, sid))
	for i := 0; i < 10; i++ {
		_, _ = ssMain.Append(ctx, sid, stateMessageRole(i), "message body for compaction turn "+strings.Repeat("x", 20))
	}

	// Create a live run owned by A so LiveRunPeer(sid) resolves replica A.
	liveRun, err := rsA.CreateRun(ctx, sid, "live on A")
	require.NoError(t, err)

	newEnv := func(rs *state.RunStore) *process.Environment {
		d := &run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace"), SessionStore: ssMain, RunRT: rs}
		d.SetConfig(cfg)
		return &process.Environment{Deps: d, Root: home, SQL: db, Control: run.NewController()}
	}
	envA, envB := newEnv(rsA), newEnv(rsB)
	sA := &Server{Home: home, Env: envA, RunRT: rsA, Sessions: ssMain}
	sB := &Server{Home: home, Env: envB, RunRT: rsB, Sessions: ssMain}

	chainA, err := ServeHTTPChain(envA, sA, http.NotFoundHandler())
	require.NoError(t, err)
	var internalHits int32
	chainAWrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == internalRunOpPath {
			atomic.AddInt32(&internalHits, 1)
		}
		chainA.ServeHTTP(w, r)
	})
	srvA := httptest.NewServer(chainAWrapped)
	defer srvA.Close()
	srvB := httptest.NewServer(chainBNoop(t, envB, sB))
	defer srvB.Close()

	require.NoError(t, rsA.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://"+strings.TrimPrefix(srvA.URL, "http://"), "host-ca"))
	require.NoError(t, rsB.RegisterReplica(ctx, state.RunOwnerKindGateway, "http://"+strings.TrimPrefix(srvB.URL, "http://"), "host-cb"))

	fwdFn := sB.agentWSDeps().ForwardInternalOp
	require.NotNil(t, fwdFn)
	fwd, status, body, ferr := fwdFn(ctx, "", sid, "agentws_compact", map[string]any{"key": sid})
	require.NoError(t, ferr)
	require.True(t, fwd, "compact should forward to session's live-run owner A")
	require.Equal(t, http.StatusOK, status, string(body))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	require.Equal(t, true, payload["ok"], string(body))
	require.Equal(t, true, payload["compacted"], string(body))
	require.Equal(t, int32(1), atomic.LoadInt32(&internalHits), "internal run-op HTTP request must physically reach A")
	bRow, _, err := ssMain.LatestCompactBoundary(ctx, sid)
	require.NoError(t, err)
	require.Greater(t, bRow, int64(0))

	// Cleanup live run row before db close to avoid reap noise.
	_ = rsA.SetStatus(ctx, liveRun.ID, state.RunStatusCancelled)
}

func chainBNoop(t *testing.T, env *process.Environment, s *Server) http.Handler {
	t.Helper()
	ch, err := ServeHTTPChain(env, s, http.NotFoundHandler())
	require.NoError(t, err)
	return ch
}

func stateMessageRole(i int) string {
	if i%2 == 0 {
		return "user"
	}
	return "assistant"
}

func TestAgentWSAgentsConfigModelsPropagationAndFirstTouch(t *testing.T) {
	ctx := context.Background()
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "c1", "object": "chat.completion", "created": 1, "model": "gpt-test",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "B3_FIRST_TOUCH_ANSWER"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 3, "total_tokens": 7},
		})
	}))
	defer llmSrv.Close()

	t.Setenv("FOREBRAIN_B3_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	boolT := true
	seedCfg := appcfg.Root{
		Gateway: appcfg.Gateway{
			AgentWSEnabled: &boolT, AgentWSPath: "/ws/agent",
			Auth: appcfg.GatewayAuth{Token: "gw-secret"},
		},
	}
	seedCfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {Primary: true, DefaultModel: "llm-b3"}}
	seedCfg.Agents.Definitions["main"] = appcfg.AgentDefinition{Primary: true, DefaultModel: "llm-b3"}
	seedCfg.Features.Memories = &boolFalse
	// Write startup-only FileRoot YAML (gateway + token) on disk.
	yamlDoc := "gateway:\n  auth:\n    token: gw-secret\n  agent_ws_enabled: true\n  agent_ws_path: /ws/agent\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(yamlDoc), 0o600))

	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.OpenStateForTest(ctx, state.StateDBPath(home))
	require.NoError(t, err)
	seedConfigRoot(t, db, seedCfg)
	_, err = (&state.LLMModelStore{DB: db}).Create(ctx, state.LLMModel{
		ID: "llm-b3", Provider: "openai", Model: "gpt-test", APIKey: "${FOREBRAIN_B3_KEY}",
		BaseURL: llmSrv.URL + "/v1", APIPath: "/chat/completions", ParamsJSON: `{"stream":false}`,
	})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	// Open installs process-wide validator/model overrides/OAuth store over
	// this test home; clear them on cleanup so later tests never touch a closed DB.
	t.Cleanup(func() {
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})

	mkReplica := func() (*process.Environment, *Server, *httptest.Server) {
		env, err := process.Open(ctx, process.OpenOptions{
			Home: home, ConfigPath: cfgPath, NoLaunchProject: true, SessionSource: "webchat",
		})
		require.NoError(t, err)
		t.Cleanup(env.Close)
		s := &Server{
			Home: home, Env: env, Runner: env.Runner, RunRT: env.Deps.RunRT,
			Sessions: env.Deps.SessionStore, MemoryStore: env.Deps.MemoryStore, Projects: env.Tenant("main").ProjectStore,
		}
		env.Runner.Events = s.RunEvents()
		s.Core = turn.New(turn.WithRunExecutor(env.NewRunExecutor("webchat", process.RunExecutorOptions{PreviewMax: 4096})))
		chain, err := ServeHTTPChain(env, s, http.NotFoundHandler())
		require.NoError(t, err)
		srv := httptest.NewServer(chain)
		t.Cleanup(srv.Close)
		return env, s, srv
	}

	envA, _, srvA := mkReplica()
	envB, _, srvB := mkReplica()
	envC, _, srvC := mkReplica()

	callWS := func(srv *httptest.Server, id, method string, params map[string]any) map[string]any {
		c := dialAgentWSChain(t, srv.URL)
		require.NoError(t, c.WriteJSON(map[string]any{"type": "req", "id": id, "method": method, "params": params}))
		return collectAgentSingleOrTerminal(t, c, id)
	}

	// 1. Replica A creates agent.
	resCreate := callWS(srvA, "cr1", "agents.create", map[string]any{"name": "User 99", "agentId": "sa-user-99"})
	require.Equal(t, true, resCreate["ok"], resCreate)

	// Repeat create -> ok:false with message containing "already exists".
	resDup := callWS(srvA, "cr2", "agents.create", map[string]any{"name": "User 99", "agentId": "sa-user-99"})
	require.Equal(t, false, resDup["ok"])
	require.Contains(t, resDup["error"].(map[string]any)["message"], "already exists")

	// A config.get immediately has entry.
	resCfgA := callWS(srvA, "cgA", "config.get", map[string]any{})
	entriesA := resCfgA["payload"].(map[string]any)["parsed"].(map[string]any)["agents"].(map[string]any)["entries"].(map[string]any)
	require.Contains(t, entriesA, "sa-user-99")

	// B has NEVER synced since create: local config snapshot still lacks sa-user-99.
	_, bHas := envB.Deps.Config().Agents.Definitions["sa-user-99"]
	require.False(t, bHas, "precondition: replica B should not have synced new agent yet")

	// B's FIRST touch is an fs op -> entrance SyncConfigFromDB makes agent visible.
	resLS := callWS(srvB, "lsB", "workspace.fs.ls", map[string]any{"agentId": "sa-user-99", "path": ".", "hideHidden": false})
	require.Equal(t, true, resLS["ok"], resLS)
	_, bHasAfter := envB.Deps.Config().Agents.Definitions["sa-user-99"]
	require.True(t, bHasAfter, "fs entrance sync must have updated B config")

	// C never synced: its FIRST agent turn (a full round) succeeds after entrance sync.
	_, cHas := envC.Deps.Config().Agents.Definitions["sa-user-99"]
	require.False(t, cHas, "precondition: replica C not synced yet")
	cConn := dialAgentWSChain(t, srvC.URL)
	require.NoError(t, cConn.WriteJSON(map[string]any{
		"type": "req", "id": "c-turn", "method": "agent",
		"params": map[string]any{
			"message": "hello from fresh replica", "sessionKey": "agent:sa-user-99:app:20261231-300000",
			"createSessionIfMissing": true, "idempotencyKey": "gateway-ws-round-b3-fresh", "timeout": 60,
		},
	}))
	var cFrames []map[string]any
	for i := 0; i < 200; i++ {
		_ = cConn.SetReadDeadline(time.Now().Add(20 * time.Second))
		_, raw, err := cConn.ReadMessage()
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		cFrames = append(cFrames, m)
		if m["type"] == "res" && m["id"] == "c-turn" {
			p, _ := m["payload"].(map[string]any)
			if m["ok"] == false || (p != nil && p["status"] != "accepted") {
				break
			}
		}
	}
	lastC := cFrames[len(cFrames)-1]
	require.Equal(t, true, lastC["ok"], "B3 first agent turn on never-synced C failed: %v", lastC)

	// B config.get now visible too.
	resCfgB := callWS(srvB, "cgB", "config.get", map[string]any{})
	entriesB := resCfgB["payload"].(map[string]any)["parsed"].(map[string]any)["agents"].(map[string]any)["entries"].(map[string]any)
	require.Contains(t, entriesB, "sa-user-99")

	// Workspace directory created on shared home.
	require.DirExists(t, filepath.Join(home, "workspaces", "sa-user-99"))

	// models.list and workspace.models.list return array shapes over WS.
	resML := callWS(srvA, "ml", "models.list", map[string]any{})
	require.Equal(t, true, resML["ok"])
	mlP := resML["payload"].(map[string]any)
	require.Contains(t, mlP, "decisionModels")
	_, isSliceDM := mlP["decisionModels"].([]any)
	require.True(t, isSliceDM, "decisionModels must be JSON array")

	resWM := callWS(srvA, "wml", "workspace.models.list", map[string]any{})
	require.Equal(t, true, resWM["ok"])
	_, isSliceM := resWM["payload"].(map[string]any)["models"].([]any)
	require.True(t, isSliceM)

	// agents.list includes created agent.
	resList := callWS(srvA, "al", "agents.list", map[string]any{})
	require.Equal(t, true, resList["ok"])
	foundAgent := false
	for _, a := range resList["payload"].(map[string]any)["agents"].([]any) {
		if a.(map[string]any)["id"] == "sa-user-99" {
			foundAgent = true
		}
	}
	require.True(t, foundAgent)
	_ = envA
}

func collectAgentSingleOrTerminal(t *testing.T, c *websocket.Conn, id string) map[string]any {
	t.Helper()
	for i := 0; i < 50; i++ {
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		_, raw, err := c.ReadMessage()
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		if m["type"] == "res" && m["id"] == id {
			p, _ := m["payload"].(map[string]any)
			if p != nil && p["status"] == "accepted" {
				continue
			}
			return m
		}
	}
	t.Fatal("no matching res frame")
	return nil
}

var boolFalse = false

func TestAgentWSDepsWithTurnStepHookPublishesCanonicalToolEvents(t *testing.T) {
	s := &Server{}
	bus := s.RunEvents()
	got := make(chan event.RunEvent, 4)
	sub := bus.Subscribe(func(evt event.RunEvent) { got <- evt })
	sub.Bind("sess-tool-hook")
	defer sub.Close()

	ctx := s.agentWSDeps().WithTurnStepHook(context.Background(), "run-tool-hook", "sess-tool-hook")
	hook := tool.StepHookFromContext(ctx, nil)
	if hook == nil {
		t.Fatal("WithTurnStepHook did not install a step hook")
	}
	hook(tool.WithRunID(ctx, "run-tool-hook"), tool.StepEvent{
		Kind: event.RunEventToolStarted, StepID: "step-hook-1", ToolName: "write_file",
		Input: map[string]any{"file_path": "x.md", "content": "hi"},
	})
	select {
	case evt := <-got:
		require.Equal(t, event.RunEventToolStarted, evt.Type)
		require.Equal(t, "run-tool-hook", evt.RunID)
		require.Equal(t, "sess-tool-hook", evt.SessionID)
	case <-time.After(2 * time.Second):
		t.Fatal("no canonical tool event published to RunEvents bus")
	}
}

package agentws

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/gorilla/websocket"
)

func startTestWSServer(t *testing.T, h *Handler, path string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		h.ServeWS(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func dialTestWS(t *testing.T, srv *httptest.Server, path string, header http.Header) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + path
	c, _, err := websocket.DefaultDialer.Dial(u, header)
	if err != nil {
		t.Fatalf("dial %s: %v", u, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func readTestFrame(t *testing.T, c *websocket.Conn) Frame {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode frame %s: %v", raw, err)
	}
	return f
}

func connectFrame(id string, mutate func(map[string]any)) map[string]any {
	params := map[string]any{
		"minProtocol": 4,
		"maxProtocol": 4,
		"client": map[string]any{
			"id": "gateway-client", "version": "0.0.1", "platform": "java", "mode": "backend",
		},
		"role": "operator",
		"caps": []string{"tool-events"},
		"auth": map[string]any{"token": "secret-token"},
	}
	if mutate != nil {
		mutate(params)
	}
	return map[string]any{"type": "req", "id": id, "method": "connect", "params": params}
}

func writeJSON(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteJSON(v); err != nil {
		t.Fatalf("write json: %v", err)
	}
}

func testConnConfig() *appcfg.Root {
	return &appcfg.Root{Gateway: appcfg.Gateway{
		AgentWSEnabled: boolPtr(true),
		Auth:           appcfg.GatewayAuth{Token: "secret-token"},
	}}
}

func TestHandshakeChallengeAndSuccess(t *testing.T) {
	h := &Handler{Config: testConnConfig}
	srv := startTestWSServer(t, h, DefaultAgentWSPath)
	c := dialTestWS(t, srv, DefaultAgentWSPath, nil)

	ch := readTestFrame(t, c)
	if ch.Type != "event" || ch.Event != "connect.challenge" {
		t.Fatalf("first frame not challenge: %+v", ch)
	}
	writeJSON(t, c, connectFrame("c1", nil))
	res := readTestFrame(t, c)
	if res.Type != "res" || string(res.ID) != `"c1"` || res.OK == nil || !*res.OK {
		t.Fatalf("expected hello ok:true res, got %+v", res)
	}
	pm, _ := json.Marshal(res.Payload)
	var hello struct {
		Type     string `json:"type"`
		Protocol int    `json:"protocol"`
		Policy   struct {
			MaxPayload     int `json:"maxPayload"`
			TickIntervalMs int `json:"tickIntervalMs"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(pm, &hello); err != nil {
		t.Fatal(err)
	}
	if hello.Type != "hello-ok" || hello.Protocol != 4 ||
		hello.Policy.MaxPayload != 26214400 || hello.Policy.TickIntervalMs != 30000 {
		t.Fatalf("bad hello-ok payload: %s", pm)
	}
}

func TestHandshakeFailureCases(t *testing.T) {
	cases := []struct {
		name     string
		method   string
		mutate   func(map[string]any)
		wantCode string
	}{
		{
			name: "wrong token in connect params", method: "connect",
			mutate:   func(p map[string]any) { p["auth"] = map[string]any{"token": "wrong"} },
			wantCode: CodeNotPaired,
		},
		{
			name: "protocol range above 4", method: "connect",
			mutate:   func(p map[string]any) { p["minProtocol"] = 5; p["maxProtocol"] = 6 },
			wantCode: CodeInvalidRequest,
		},
		{
			name: "protocol range below 4", method: "connect",
			mutate:   func(p map[string]any) { p["minProtocol"] = 2; p["maxProtocol"] = 3 },
			wantCode: CodeInvalidRequest,
		},
		{
			name: "non-operator role", method: "connect",
			mutate:   func(p map[string]any) { p["role"] = "viewer" },
			wantCode: CodeForbidden,
		},
		{
			name: "first method not connect", method: "agents.list",
			mutate:   nil,
			wantCode: CodeInvalidRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{Config: testConnConfig}
			srv := startTestWSServer(t, h, DefaultAgentWSPath)
			c := dialTestWS(t, srv, DefaultAgentWSPath, nil)
			if ch := readTestFrame(t, c); ch.Event != "connect.challenge" {
				t.Fatalf("no challenge: %+v", ch)
			}
			req := connectFrame("h1", tc.mutate)
			req["method"] = tc.method
			writeJSON(t, c, req)
			res := readTestFrame(t, c)
			if res.OK == nil || *res.OK || res.Error == nil {
				t.Fatalf("expected failure res, got %+v", res)
			}
			if res.Error.Code != tc.wantCode {
				t.Fatalf("error code = %s, want %s (%+v)", res.Error.Code, tc.wantCode, res.Error)
			}
			if string(res.ID) != `"h1"` {
				t.Fatalf("id not echoed: %s", res.ID)
			}
		})
	}
}

func TestHandshakeDoesNotReadHeaderOrQueryToken(t *testing.T) {
	h := &Handler{Config: testConnConfig}
	srv := startTestWSServer(t, h, DefaultAgentWSPath)
	hdr := http.Header{"Authorization": []string{"Bearer secret-token"}}
	c, _, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(srv.URL, "http")+DefaultAgentWSPath+"?token=secret-token", hdr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = readTestFrame(t, c)
	// Wrong token in frame even though header and query carry the right one.
	writeJSON(t, c, connectFrame("c-hdr", func(p map[string]any) {
		p["auth"] = map[string]any{"token": "wrong"}
	}))
	res := readTestFrame(t, c)
	if res.Error == nil || res.Error.Code != CodeNotPaired {
		t.Fatalf("header/query token rescued bad connect token: %+v", res)
	}
}

func TestPingPongProtocolLevel(t *testing.T) {
	h := &Handler{Config: testConnConfig}
	srv := startTestWSServer(t, h, DefaultAgentWSPath)
	c := dialTestWS(t, srv, DefaultAgentWSPath, nil)
	_ = readTestFrame(t, c)
	writeJSON(t, c, connectFrame("c1", nil))
	if res := readTestFrame(t, c); res.OK == nil || !*res.OK {
		t.Fatalf("hello failed: %+v", res)
	}

	pongCh := make(chan string, 1)
	c.SetPongHandler(func(appData string) error {
		pongCh <- appData
		return nil
	})
	if err := c.WriteControl(websocket.PingMessage, []byte("ping-payload-1"), time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Pong is delivered by the read loop, so pump reads until it arrives.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}()
	select {
	case got := <-pongCh:
		if got != "ping-payload-1" {
			t.Fatalf("pong payload = %q, want ping-payload-1", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no pong received within timeout")
	}
	_ = c.Close()
	<-done
}

func TestReadLimitEnforcedClosesConnection(t *testing.T) {
	h := &Handler{Config: testConnConfig, maxPayloadOverride: 4096}
	srv := startTestWSServer(t, h, DefaultAgentWSPath)
	c := dialTestWS(t, srv, DefaultAgentWSPath, nil)
	_ = readTestFrame(t, c)
	writeJSON(t, c, connectFrame("c1", nil))
	res := readTestFrame(t, c)
	// Policy still advertises the contractual 26214400.
	pm, _ := json.Marshal(res.Payload)
	if !bytes.Contains(pm, []byte(`"maxPayload":26214400`)) {
		t.Fatalf("hello policy maxPayload = %s", pm)
	}
	// Oversized message beyond the configured read limit must close the conn.
	oversized := append([]byte(`{"type":"req","id":"big","method":"noop","params":"`), bytes.Repeat([]byte("a"), 8192)...)
	oversized = append(oversized, []byte(`"}`)...)
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteMessage(websocket.TextMessage, oversized); err != nil {
		t.Fatalf("write oversized: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	closed := false
	for i := 0; i < 3; i++ {
		if _, _, err := c.ReadMessage(); err != nil {
			closed = true
			break
		}
	}
	if !closed {
		t.Fatal("connection still open after read-limit violation")
	}
}

func TestDisabledSwitchReturns404WithoutUpgrade(t *testing.T) {
	cfg := testConnConfig()
	off := false
	cfg.Gateway.AgentWSEnabled = &off
	h := &Handler{Config: func() *appcfg.Root { return cfg }}
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	defer srv.Close()
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/agent", nil)
	if err == nil {
		t.Fatal("disabled endpoint upgraded a websocket")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %v, want 404", resp)
	}
}

func TestCustomTrailingSlashMountPath(t *testing.T) {
	cfg := testConnConfig()
	cfg.Gateway.AgentWSPath = "/chatibsharness2/"
	h := &Handler{Config: func() *appcfg.Root { return cfg }}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cfg.Gateway.EffectiveAgentWSPath() {
			http.NotFound(w, r)
			return
		}
		h.ServeWS(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := dialTestWS(t, srv, "/chatibsharness2/", nil)
	if ch := readTestFrame(t, c); ch.Event != "connect.challenge" {
		t.Fatalf("no challenge on trailing-slash mount: %+v", ch)
	}
	writeJSON(t, c, connectFrame("c1", nil))
	if res := readTestFrame(t, c); res.OK == nil || !*res.OK {
		t.Fatalf("handshake failed on /chatibsharness2/: %+v", res)
	}

	// Without the slash the exact path does not match (ServeMux redirects or
	// our exact check 404s).
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/chatibsharness2", nil)
	if err == nil {
		c2, _, _ := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/chatibsharness2", nil)
		if c2 != nil {
			c2.Close()
		}
		t.Fatal("non-slash path unexpectedly upgraded")
	}
	if resp == nil || (resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMovedPermanently) {
		t.Fatalf("expected 404/redirect for non-configured path, got %v", resp)
	}
}

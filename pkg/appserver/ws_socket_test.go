package appserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/gateway"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/gorilla/websocket"
)

type wsNotify struct {
	method string
	params json.RawMessage
}

// buildTestCore opens a real per-window core against a scratch home, seeded
// with the one model an agent switch needs.
func buildTestCore(t *testing.T) (*gateway.CoreServer, http.Handler) {
	t.Helper()
	seedHome(t)
	core, handler, err := Build(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return core, handler
}

// seedHome writes a scratch home's configuration and model row and points the
// process at it, for a case that drives Build or Serve on its own.
func seedHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("FOREBRAIN_HOME", home)
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n" +
		"    review:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-review\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedDB, err := state.OpenStateFromHome(context.Background(), home, "")
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	if _, err := (&state.LLMModelStore{DB: seedDB}).Create(context.Background(), state.LLMModel{
		ID: "llm-test", Provider: "openai", Model: "gpt-review",
		BaseURL: "http://localhost:0/v1", APIKey: "test-key",
	}); err != nil {
		t.Fatalf("seed model: %v", err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatal(err)
	}
	return home
}

// startStdioTestServer wires a real app-server channel between two in-memory
// pipes: the returned client plays the host, the core serves the sockets.
func startStdioTestServer(t *testing.T) (*lsp.Conn, <-chan wsNotify, *gateway.CoreServer, context.CancelFunc, *wsHost, func() error) {
	t.Helper()
	core, handler := buildTestCore(t)
	host := newWSHost(core.Server)
	ctx, cancel := context.WithCancel(context.Background())
	clientRead, serverWrite := io.Pipe() // the server answers here
	serverRead, clientWrite := io.Pipe() // the client requests here
	notify := make(chan wsNotify, 2048)
	done := make(chan error, 1)
	go func() {
		done <- serveChannelWithHost(ctx, serverRead, serverWrite, handler, host, Options{})
		_ = serverWrite.Close()
	}()
	client := lsp.NewConn(clientRead, clientWrite, lsp.ConnOptions{
		OnNotify: func(method string, params json.RawMessage) {
			select {
			case notify <- wsNotify{method: method, params: params}:
			default:
			}
		},
		MaxMessageBytes:   128 << 20,
		MaxOutboxBytes:    128 << 20,
		WriteStallTimeout: 10 * time.Minute,
	})
	var once sync.Once
	var exitErr error
	wait := func() error {
		once.Do(func() { exitErr = <-done })
		return exitErr
	}
	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		finished := make(chan struct{})
		go func() {
			_ = wait()
			close(finished)
		}()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("the app-server channel did not exit")
		}
		core.Close()
	})
	return client, notify, core, cancel, host, wait
}

func openWS(t *testing.T, client *lsp.Conn, notify <-chan wsNotify) int {
	t.Helper()
	var res struct {
		Socket int `json:"socket"`
	}
	if err := client.Call(context.Background(), "ws.open", nil, &res); err != nil {
		t.Fatalf("ws.open: %v", err)
	}
	if notify == nil {
		return res.Socket
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case n := <-notify:
			if n.method != "ws.state" {
				continue
			}
			var p struct {
				Socket int  `json:"socket"`
				Up     bool `json:"up"`
			}
			if err := json.Unmarshal(n.params, &p); err != nil {
				t.Fatalf("decode ws.state: %v", err)
			}
			if p.Socket == res.Socket && p.Up {
				return res.Socket
			}
		case <-deadline:
			t.Fatal("timed out waiting for the socket to come up")
			return -1
		}
	}
}

func sendWS(t *testing.T, client *lsp.Conn, socket int, frame string) {
	t.Helper()
	var reply any
	if err := client.Call(context.Background(), "ws.send", map[string]any{"socket": socket, "data": frame}, &reply); err != nil {
		t.Fatalf("ws.send: %v", err)
	}
}

// nextWSFrame returns the next non-connected frame's op and raw payload.
func nextWSFrame(t *testing.T, notify <-chan wsNotify) (string, []byte) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case n := <-notify:
			if n.method != "ws.frame" {
				continue
			}
			var p struct {
				Socket int    `json:"socket"`
				Data   string `json:"data"`
			}
			if err := json.Unmarshal(n.params, &p); err != nil {
				t.Fatalf("decode ws.frame: %v", err)
			}
			var msg struct {
				Op string `json:"op"`
			}
			if err := json.Unmarshal([]byte(p.Data), &msg); err != nil {
				t.Fatalf("decode socket frame: %v", err)
			}
			// Live state that a binding publishes beside the answers: it is not
			// an operation response and may interleave with one.
			if msg.Op == "connected" || msg.Op == "mcp_status_event" {
				continue
			}
			return msg.Op, []byte(p.Data)
		case <-deadline:
			t.Fatal("timed out waiting for a ws.frame")
			return "", nil
		}
	}
}

// TestWSInboundOpsAreSerializedOverStdio pins the queue contract: three ops
// sent back-to-back are answered in order, so a bind lands before the mode
// query and the query before the turn it precedes.
func TestWSInboundOpsAreSerializedOverStdio(t *testing.T) {
	client, notify, core, _, _, _ := startStdioTestServer(t)
	ctx := context.Background()
	socket := openWS(t, client, notify)
	if err := core.Env.Deps.SessionStore.Ensure(ctx, "s-order", "s-order"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	sendWS(t, client, socket, `{"request_id":"r1","session_id":"s-order","op":"bind_session"}`)
	sendWS(t, client, socket, `{"request_id":"r2","session_id":"s-order","op":"query_mode"}`)
	sendWS(t, client, socket, `{"request_id":"r3","session_id":"s-order","op":"start_run","message":{"content":"hello"}}`)

	if op, _ := nextWSFrame(t, notify); op != "session_bound" {
		t.Fatalf("first op = %q, want session_bound (order broken)", op)
	}
	if op, _ := nextWSFrame(t, notify); op != "mode_state" {
		t.Fatalf("second op = %q, want mode_state (order broken)", op)
	}
	if op, _ := nextWSFrame(t, notify); op != "session_bound" {
		t.Fatalf("third message began with %q, want the session_bound that precedes a turn", op)
	}
	switch op, _ := nextWSFrame(t, notify); op {
	case "run_started", "run_warning", "turn_withdrawn", "run_error", "turn_refused":
	default:
		t.Fatalf("start_run outcome = %q, want a run lifecycle answer", op)
	}
}

// TestStdioSocketStreamsRunEventsAsFrames proves canonical run events reach the
// host as ws.frame notifications carrying the same wire message the network
// socket would have written.
func TestStdioSocketStreamsRunEventsAsFrames(t *testing.T) {
	client, notify, core, _, _, _ := startStdioTestServer(t)
	ctx := context.Background()
	socket := openWS(t, client, notify)
	if err := core.Env.Deps.SessionStore.Ensure(ctx, "s-stream", "s-stream"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	sendWS(t, client, socket, `{"request_id":"r1","session_id":"s-stream","op":"bind_session"}`)
	if op, _ := nextWSFrame(t, notify); op != "session_bound" {
		t.Fatalf("bind op = %q, want session_bound", op)
	}
	run, err := core.Env.Deps.RunRT.CreateRun(ctx, "s-stream", "seed")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	evt := event.NewRunEvent("evt-stdio-1", run.ID, "s-stream", event.RunEventTurnStarted, event.TurnStartedPayload{}, time.Now())
	if err := core.Server.RunEvents().Publish(ctx, evt); err != nil {
		t.Fatalf("publish run event: %v", err)
	}
	op, raw := nextWSFrame(t, notify)
	if op != "run_event" {
		t.Fatalf("streamed op = %q, want run_event", op)
	}
	var msg struct {
		Data struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
			RunID     string `json:"run_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if msg.Data.Type != event.RunEventTurnStarted || msg.Data.SessionID != "s-stream" || msg.Data.RunID != run.ID {
		t.Fatalf("run_event payload = %+v", msg.Data)
	}
}

// TestStdioSocketsCloseWhenChannelExits covers EOF/shutdown: canceling the
// channel ends every socket and tells the host.
func TestStdioSocketsCloseWhenChannelExits(t *testing.T) {
	client, _, _, cancel, host, wait := startStdioTestServer(t)
	socket := openWS(t, client, nil)
	cancel()
	if err := wait(); err != nil {
		t.Fatalf("the app-server channel returned %v, want nil", err)
	}
	if host.socket(socket) != nil {
		t.Fatal("the socket is still registered after the channel exited")
	}
}

// TestStdioSocketControlAndReadMapping pins how the duplex maps the WebSocket
// mechanics: ping becomes a notification, close carries its code, a missed
// deadline ends the read, and a too-large frame is refused.
func TestStdioSocketControlAndReadMapping(t *testing.T) {
	h := newWSHost(nil)
	s := &stdioSocket{
		id:            1,
		host:          h,
		inbound:       make(chan []byte, 4),
		outbound:      make(chan wsOutbound, 8),
		done:          make(chan struct{}),
		deadlineMoved: make(chan struct{}, 1),
	}
	h.sockets[s.id] = s

	if err := s.WriteControl(websocket.PingMessage, nil, time.Time{}); err != nil {
		t.Fatalf("ping: %v", err)
	}
	out := <-s.outbound
	if out.method != "ws.ping" {
		t.Fatalf("ping mapped to %q, want ws.ping", out.method)
	}

	// A pong handler renews the deadline, exactly as the network path does.
	ponged := make(chan struct{}, 1)
	s.SetPongHandler(func(string) error { ponged <- struct{}{}; return nil })
	s.pong("")
	select {
	case <-ponged:
	default:
		t.Fatal("pong handler was not called")
	}

	// Read limit: a frame over it is refused rather than buffered.
	s.SetReadLimit(2)
	s.inbound <- []byte("abc")
	if _, _, err := s.ReadMessage(); err == nil || err.Error() != "appserver: ws frame exceeds 2 bytes" {
		t.Fatalf("oversized frame err = %v", err)
	}

	// Read deadline: expired means the peer went quiet.
	_ = s.SetReadDeadline(time.Now().Add(-time.Second))
	if _, _, err := s.ReadMessage(); !errors.Is(err, errWSIdle) {
		t.Fatalf("ReadMessage err = %v, want errWSIdle", err)
	}
	_ = s.SetReadDeadline(time.Time{})

	// Close control carries the code and reason, then ends the socket.
	payload := websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "reconnect with cursor")
	if err := s.WriteControl(websocket.CloseMessage, payload, time.Time{}); err != nil {
		t.Fatalf("close: %v", err)
	}
	out = <-s.outbound
	if out.method != "ws.state" {
		t.Fatalf("close mapped to %q, want ws.state", out.method)
	}
	params, _ := out.params.(map[string]any)
	code, _ := params["code"].(int)
	if params["up"] != false || code != websocket.CloseTryAgainLater || params["error"] != "reconnect with cursor" {
		t.Fatalf("close params = %+v", params)
	}
	if h.socket(s.id) != nil {
		t.Fatal("a closed socket is still registered")
	}
}

// TestStdioSocketReadDeadlineMovesWhileBlocked pins the pong renewal: the
// gateway refreshes the deadline when the host answers a ping, and a read
// already blocked must restart its clock from the new deadline instead of
// dying on the one it entered with.
func TestStdioSocketReadDeadlineMovesWhileBlocked(t *testing.T) {
	h := newWSHost(nil)
	s := &stdioSocket{
		id:            1,
		host:          h,
		inbound:       make(chan []byte, 4),
		outbound:      make(chan wsOutbound, 8),
		done:          make(chan struct{}),
		deadlineMoved: make(chan struct{}, 1),
	}
	h.sockets[s.id] = s

	read := make(chan error, 1)
	_ = s.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	go func() {
		_, _, err := s.ReadMessage()
		read <- err
	}()

	// The host answers a ping 100ms into the read: the deadline moves out 2s.
	time.Sleep(100 * time.Millisecond)
	_ = s.SetReadDeadline(time.Now().Add(2 * time.Second))
	select {
	case err := <-read:
		t.Fatalf("the read ended on the deadline it entered with, not the renewed one: %v", err)
	case <-time.After(500 * time.Millisecond):
	}

	// An expired deadline still ends the read, and at once.
	_ = s.SetReadDeadline(time.Now().Add(-time.Second))
	select {
	case err := <-read:
		if !errors.Is(err, errWSIdle) {
			t.Fatalf("ReadMessage err = %v, want errWSIdle", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an expired read deadline did not end the blocked read")
	}
}

// TestRPCCancelCancelsInFlightRequest proves $/cancelRequest reaches the
// request context without the lsp read loop having to know about cancellation.
func TestRPCCancelCancelsInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		w.WriteHeader(http.StatusOK)
		close(finished)
	})
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveChannel(context.Background(), inRead, outWrite, handler, nil, Options{})
		_ = outWrite.Close()
	}()
	client := lsp.NewConn(outRead, inWrite, lsp.ConnOptions{MaxMessageBytes: 128 << 20, MaxOutboxBytes: 128 << 20})
	defer client.Close()

	var reply any
	callErr := make(chan error, 1)
	go func() {
		callErr <- client.Call(context.Background(), "http",
			json.RawMessage(`{"method":"GET","path":"/api/v1/projects"}`), &reply)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the request handler never started")
	}
	// The first client request is id 0; the host cancels by naming it.
	if err := client.Notify("$/cancelRequest", map[string]any{"id": 0}); err != nil {
		t.Fatalf("send $/cancelRequest: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the in-flight request was not cancelled")
	}
	select {
	case err := <-callErr:
		if err != nil {
			t.Fatalf("Call returned %v, want the cancelled handler's answer", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not return")
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("channel did not exit after EOF")
	}
}

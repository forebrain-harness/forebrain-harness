package agentws

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/gorilla/websocket"
)

// Handler serves the external agent WS agent WS endpoint and its RPC methods.
// It is assembled by the gateway Server (which wires core/store callbacks)
// and can also be driven standalone in tests.
type Handler struct {
	// Config returns the live configuration (gateway token, agents, gateway
	// agentws settings). Required.
	Config func() *appcfg.Root
	// Home is FOREBRAIN_HOME (shared NAS home in deployments).
	Home string

	// Deps carries the engine and cross-replica seams injected by the gateway
	// package (agentws never imports gateway, avoiding an import cycle).
	Deps Deps

	// maxPayloadOverride lets tests exercise the read limit without shipping
	// 25 MiB frames; zero uses MaxPayloadBytes.
	maxPayloadOverride int64
	// connectTimeout bounds the connect handshake read (default 30s).
	connectTimeout time.Duration

	astateOnce sync.Once
	astate     *handlerAgentState
}

const defaultConnectTimeout = 30 * time.Second

func (h *Handler) maxPayload() int64 {
	if h != nil && h.maxPayloadOverride > 0 {
		return h.maxPayloadOverride
	}
	return MaxPayloadBytes
}

func (h *Handler) connectDeadline() time.Duration {
	if h != nil && h.connectTimeout > 0 {
		return h.connectTimeout
	}
	return defaultConnectTimeout
}

// Enabled reports whether the agentws switch is on in live config.
func (h *Handler) Enabled() bool {
	if h == nil || h.Config == nil {
		return false
	}
	cfg := h.Config()
	return cfg != nil && cfg.Gateway.EffectiveAgentWS()
}

// WSPath returns the configured exact WS upgrade path.
func (h *Handler) WSPath() string {
	if h == nil || h.Config == nil || h.Config() == nil {
		return DefaultAgentWSPath
	}
	return h.Config().Gateway.EffectiveAgentWSPath()
}

// FSPrefix returns the derived HTTP fs prefix (TrimSuffix of the WS path).
func (h *Handler) FSPrefix() string {
	return strings.TrimSuffix(h.WSPath(), "/")
}

var upgrader = websocket.Upgrader{}

// ServeWS upgrades an external agent WS WebSocket connection. Callers mount this only
// after checking h.Enabled() and exact path equality; it also refuses with 404
// itself when the switch is off so it is safe to mount directly.
func (h *Handler) ServeWS(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := newConn(conn, h.maxPayload())
	h.serveSocket(r.Context(), c)
}

// ServeHTTP is an alias so Handler can be mounted as an http.Handler on the WS
// route (checks method/path externally).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.ServeWS(w, r)
}

// Conn wraps one authenticated (or handshaking) WebSocket with serialized
// writes. Gorilla allows one concurrent reader and one writer, never two
// writers: every outgoing frame funnels through writeMu.
type Conn struct {
	socket *websocket.Conn
	mu     sync.Mutex
	closed bool
	caps   []string
}

func newConn(socket *websocket.Conn, maxPayload int64) *Conn {
	conn := &Conn{socket: socket}
	socket.SetReadLimit(maxPayload)
	// Explicit protocol-level ping -> pong (Java sets connectionLostTimeout
	// to 120s and relies on pongs, not application frames).
	socket.SetPingHandler(func(appData string) error {
		return socket.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(10*time.Second))
	})
	return conn
}

// HasCap reports whether the client declared a capability in connect params.
func (c *Conn) HasCap(name string) bool {
	if c == nil {
		return false
	}
	return slices.Contains(c.caps, name)
}

// Send writes one JSON frame with a bounded write deadline.
func (c *Conn) Send(v any) error {
	if c == nil || c.socket == nil {
		return errors.New("nil websocket")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("websocket closed")
	}
	_ = c.socket.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.socket.WriteJSON(v)
}

// SendResponse writes an ok res frame.
func (c *Conn) SendResponse(id json.RawMessage, payload any) error {
	return c.Send(ResponseFrame(id, payload))
}

// SendError writes an error res frame.
func (c *Conn) SendError(id json.RawMessage, rpcErr *ErrorBody) error {
	return c.Send(ErrorResponseFrame(id, rpcErr))
}

// Close closes the socket idempotently.
func (c *Conn) Close() {
	if c == nil || c.socket == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	_ = c.socket.Close()
}

type connectParams struct {
	MinProtocol int `json:"minProtocol"`
	MaxProtocol int `json:"maxProtocol"`
	Client      struct {
		ID       string `json:"id"`
		Version  string `json:"version"`
		Platform string `json:"platform"`
		Mode     string `json:"mode"`
	} `json:"client"`
	Role string   `json:"role"`
	Caps []string `json:"caps"`
	Auth struct {
		Token string `json:"token"`
	} `json:"auth"`
}

func (h *Handler) serveSocket(httpCtx context.Context, c *Conn) {
	defer c.Close()
	// Connection context outlives the socket for already-admitted agent runs
	// (external-agent orphan semantics: disconnect never cancels an in-flight run),
	// so dispatch uses WithoutCancel below; socket reads still stop here.
	_ = httpCtx

	if err := c.Send(EventFrame("connect.challenge", map[string]any{
		"ts": time.Now().UnixMilli(),
	})); err != nil {
		return
	}
	_ = c.socket.SetReadDeadline(time.Now().Add(h.connectDeadline()))
	raw, err := readNextMessage(c.socket)
	if err != nil {
		return
	}
	f, err := parseRequest(raw)
	if err != nil {
		_ = c.SendError(nil, Errf(CodeInvalidRequest, err.Error(), nil))
		return
	}
	if f.Method != "connect" {
		_ = c.SendError(f.ID, Errf(CodeInvalidRequest, "first request must be connect", nil))
		return
	}
	var cp connectParams
	if len(f.Params) > 0 {
		if err := json.Unmarshal(f.Params, &cp); err != nil {
			_ = c.SendError(f.ID, Errf(CodeInvalidRequest, "invalid connect params", nil))
			return
		}
	}
	if cp.MinProtocol <= 0 || cp.MinProtocol > ProtocolVersion || cp.MaxProtocol < ProtocolVersion {
		_ = c.SendError(f.ID, Errf(CodeInvalidRequest, "protocol version mismatch: server speaks protocol 4", nil))
		return
	}
	if cp.Role != "operator" {
		_ = c.SendError(f.ID, Errf(CodeForbidden, "role must be operator", nil))
		return
	}
	cfg := h.Config()
	expectedToken := ""
	if cfg != nil {
		expectedToken = strings.TrimSpace(cfg.Gateway.Auth.Token)
	}
	gotToken := strings.TrimSpace(cp.Auth.Token)
	if expectedToken == "" || len(gotToken) != len(expectedToken) ||
		subtle.ConstantTimeCompare([]byte(gotToken), []byte(expectedToken)) != 1 {
		_ = c.SendError(f.ID, Errf(CodeNotPaired, "gateway token mismatch", nil))
		return
	}
	c.caps = append([]string(nil), cp.Caps...)

	hello := map[string]any{
		"type":     "hello-ok",
		"protocol": ProtocolVersion,
		"server": map[string]any{
			"name": "forebrain",
		},
		"auth": map[string]any{
			"role": "operator",
		},
		"policy": map[string]any{
			"maxPayload":     MaxPayloadBytes,
			"tickIntervalMs": TickIntervalMs,
		},
	}
	if err := c.SendResponse(f.ID, hello); err != nil {
		return
	}
	_ = c.socket.SetReadDeadline(time.Time{})

	connCtx := context.WithoutCancel(context.Background())
	for {
		raw, err := readNextMessage(c.socket)
		if err != nil {
			return
		}
		f, perr := parseRequest(raw)
		if perr != nil {
			_ = c.SendError(f.ID, Errf(CodeInvalidRequest, perr.Error(), nil))
			continue
		}
		// Never run a method on the read loop: `agent` blocks until the turn
		// settles while `chat.abort` or further short RPCs arrive on sockets.
		go func(frame Frame) {
			defer func() {
				if rec := recover(); rec != nil {
					slog.Error("agentws rpc handler panic", "method", frame.Method, "panic", rec)
					_ = c.SendError(frame.ID, Errf(CodeUnavailable, "internal error handling request", nil))
				}
			}()
			h.handleRequest(connCtx, c, frame)
		}(f)
	}
}

func readNextMessage(socket *websocket.Conn) ([]byte, error) {
	for {
		mt, data, err := socket.ReadMessage()
		if err != nil {
			return nil, err
		}
		if mt != websocket.TextMessage && mt != websocket.BinaryMessage {
			continue
		}
		return data, nil
	}
}

// handleRequest routes one authenticated req frame. Method handlers live in
// the method-family files of this package (agent.go, fs.go, skills.go, etc.).
func (h *Handler) handleRequest(ctx context.Context, c *Conn, f Frame) {
	switch f.Method {
	case "agent":
		h.handleAgentRPC(ctx, c, f.ID, f.Params)
	case "chat.abort":
		h.handleChatAbort(ctx, c, f.ID, f.Params)
	default:
		if IsWorkspaceFSMethod(f.Method) {
			h.HandleFSRequest(f.ID, c, f.Method, f.Params)
			return
		}
		if IsSkillOrCompactMethod(f.Method) {
			h.handleSkillOrCompact(c, f)
			return
		}
		if IsAgentConfigMethod(f.Method) {
			h.handleAgentConfig(c, f)
			return
		}
		_ = c.SendError(f.ID, Errf(CodeInvalidRequest, "unsupported method: "+f.Method, map[string]any{"reason": "unknown_method"}))
	}
}

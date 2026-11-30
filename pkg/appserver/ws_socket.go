package appserver

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/gateway"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/gorilla/websocket"
)

// errWSIdle ends a stdio socket whose peer stopped answering the read deadline,
// the same way a WebSocket read deadline ends a network socket.
var errWSIdle = errors.New("appserver: ws read deadline exceeded")

// wsOutbound is one notification pushed onto the JSON-RPC channel.
type wsOutbound struct {
	method string
	params any
}

// chatServer serves a chat socket over a duplex. *gateway.Server implements it.
type chatServer interface {
	ServeStdioChatSocket(context.Context, wsDuplex)
}

// wsDuplex is the gateway's socket abstraction, aliased so the adapter and
// *gateway.Server share one interface type.
type wsDuplex = gateway.WSDuplex

// stdioSocket is one chat socket carried on the app-server's stdio channel.
// The inbound channel is the socket's serial queue: ws.send appends to it and
// the gateway's own reader drains it in order, so a frame sent while an earlier
// operation is still running waits its turn instead of jumping ahead. Frames
// go out as ws.frame notifications; link changes are ws.state.
type stdioSocket struct {
	id       int
	host     *wsHost
	inbound  chan []byte
	outbound chan wsOutbound
	done     chan struct{}

	closeOnce sync.Once

	readMu       sync.Mutex
	readLimit    int64
	readDeadline time.Time
	// deadlineMoved wakes a read blocked on the deadline it entered with, so a
	// pong's SetReadDeadline really renews the 75s idle timer the way gorilla's
	// SetReadDeadline interrupts a blocked network read. Capacity 1: one pending
	// wake is all a moved deadline needs. It is created with the socket (see
	// dispatchWS); a nil channel never signals, which would leave the read on
	// its first deadline.
	deadlineMoved chan struct{}

	pongMu      sync.Mutex
	pongHandler func(appData string) error
}

func (s *stdioSocket) ReadMessage() (int, []byte, error) {
	if s == nil {
		return 0, nil, io.EOF
	}
	for {
		s.readMu.Lock()
		deadline := s.readDeadline
		limit := s.readLimit
		s.readMu.Unlock()
		var timer *time.Timer
		var expired <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, nil, errWSIdle
			}
			timer = time.NewTimer(wait)
			expired = timer.C
		}
		select {
		case data := <-s.inbound:
			stopReadTimer(timer)
			if limit > 0 && int64(len(data)) > limit {
				return 0, nil, fmt.Errorf("appserver: ws frame exceeds %d bytes", limit)
			}
			return len(data), data, nil
		case <-expired:
			stopReadTimer(timer)
			return 0, nil, errWSIdle
		case <-s.deadlineMoved:
			// The deadline moved under this read: renew the clock from the new
			// one instead of dying on the one this read entered with.
			stopReadTimer(timer)
		case <-s.done:
			stopReadTimer(timer)
			return 0, nil, io.EOF
		}
	}
}

// stopReadTimer releases a read's timer on whichever branch won the select, so
// a socket that lives for hours does not leak one timer per read.
func stopReadTimer(timer *time.Timer) {
	if timer == nil {
		return
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func (s *stdioSocket) WriteJSON(v any) error {
	if s == nil {
		return io.EOF
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.emit(wsOutbound{method: "ws.frame", params: map[string]any{"socket": s.id, "data": string(raw)}})
}

// WriteControl maps the WebSocket control frames the chat socket uses onto
// notifications: a ping asks the host for a pong, a close ends the socket with
// the same code and reason it would have sent on the wire.
func (s *stdioSocket) WriteControl(messageType int, data []byte, _ time.Time) error {
	if s == nil {
		return io.EOF
	}
	switch messageType {
	case websocket.PingMessage:
		return s.emit(wsOutbound{method: "ws.ping", params: map[string]any{"socket": s.id}})
	case websocket.CloseMessage:
		code := websocket.CloseNormalClosure
		reason := ""
		if len(data) >= 2 {
			code = int(binary.BigEndian.Uint16(data[:2]))
			reason = string(data[2:])
		}
		s.emitState(false, code, reason)
		_ = s.Close()
		return nil
	default:
		return nil
	}
}

func (s *stdioSocket) SetReadLimit(limit int64) {
	if s == nil {
		return
	}
	s.readMu.Lock()
	s.readLimit = limit
	s.readMu.Unlock()
}

func (s *stdioSocket) SetReadDeadline(t time.Time) error {
	if s == nil {
		return io.EOF
	}
	s.readMu.Lock()
	s.readDeadline = t
	s.readMu.Unlock()
	select {
	case s.deadlineMoved <- struct{}{}:
	default:
	}
	return nil
}

func (s *stdioSocket) SetPongHandler(h func(appData string) error) {
	if s == nil {
		return
	}
	s.pongMu.Lock()
	s.pongHandler = h
	s.pongMu.Unlock()
}

func (s *stdioSocket) pong(appData string) {
	if s == nil {
		return
	}
	s.pongMu.Lock()
	handler := s.pongHandler
	s.pongMu.Unlock()
	if handler != nil {
		_ = handler(appData)
	}
}

func (s *stdioSocket) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.emitState(false, websocket.CloseNormalClosure, "closed")
		close(s.done)
		s.host.remove(s.id)
	})
	return nil
}

func (s *stdioSocket) emit(out wsOutbound) error {
	select {
	case s.outbound <- out:
		return nil
	case <-s.done:
		return io.EOF
	}
}

func (s *stdioSocket) emitState(up bool, code int, errMsg string) {
	_ = s.emit(wsOutbound{method: "ws.state", params: map[string]any{"socket": s.id, "up": up, "code": code, "error": errMsg}})
}

// pump is the socket's only writer: gateway goroutines emit, this goroutine
// hands them to the JSON-RPC channel in arrival order.
func (s *stdioSocket) pump() {
	for {
		select {
		case out := <-s.outbound:
			if conn := s.host.getConn(); conn != nil {
				_ = conn.Notify(out.method, out.params)
			}
		case <-s.done:
			// Drain what was already queued: a closing socket still delivers
			// its last ws.state to the host.
			for {
				select {
				case out := <-s.outbound:
					if conn := s.host.getConn(); conn != nil {
						_ = conn.Notify(out.method, out.params)
					}
				default:
					return
				}
			}
		}
	}
}

// wsHost owns the chat sockets of one app-server process: their registry and
// the request cancellation that rpcCancel drives.
type wsHost struct {
	// conn is set right after NewConn starts its loops, so a fast first
	// request could otherwise be served before the field write is visible.
	conn    atomic.Pointer[lsp.Conn]
	chat    chatServer
	cancels sync.Map
	// life outlives any single request: a socket belongs to the channel, not to
	// the ws.open call that created it, so it must not die when that call's
	// request context is cancelled.
	life       context.Context
	lifeCancel context.CancelFunc

	mu      sync.Mutex
	sockets map[int]*stdioSocket
	next    int
	pumps   sync.WaitGroup
}

func newWSHost(chat chatServer) *wsHost {
	life, cancel := context.WithCancel(context.Background())
	return &wsHost{chat: chat, life: life, lifeCancel: cancel, sockets: map[int]*stdioSocket{}}
}

// dispatch answers the app-server's RPC surface: the HTTP proxy and the chat
// socket methods share one JSON-RPC channel.
func (h *wsHost) dispatch(ctx context.Context, handler http.Handler, method string, params json.RawMessage) (any, error) {
	switch method {
	case "ws.open", "ws.send", "ws.close", "ws.pong":
		return h.dispatchWS(ctx, method, params)
	default:
		return DispatchRPC(ctx, handler, method, params)
	}
}

func (h *wsHost) dispatchWS(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "ws.open":
		if h == nil || h.chat == nil {
			return nil, errors.New("appserver: chat socket unavailable")
		}
		h.mu.Lock()
		id := h.next
		h.next++
		h.mu.Unlock()
		s := &stdioSocket{
			id:            id,
			host:          h,
			inbound:       make(chan []byte, 256),
			outbound:      make(chan wsOutbound, 256),
			done:          make(chan struct{}),
			deadlineMoved: make(chan struct{}, 1),
		}
		h.mu.Lock()
		h.sockets[id] = s
		h.mu.Unlock()
		h.pumps.Add(1)
		go func() {
			defer h.pumps.Done()
			s.pump()
		}()
		s.emitState(true, websocket.CloseNormalClosure, "")
		go func() {
			<-h.life.Done()
			_ = s.Close()
		}()
		go h.chat.ServeStdioChatSocket(h.life, s)
		return map[string]any{"socket": id}, nil
	case "ws.send":
		var p struct {
			Socket int    `json:"socket"`
			Data   string `json:"data"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("ws.send: params required: %w", err)
		}
		if strings.TrimSpace(p.Data) == "" {
			return nil, errors.New("ws.send: string data required")
		}
		h.send(p.Socket, p.Data)
		return nil, nil
	case "ws.close":
		var p struct {
			Socket int `json:"socket"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("ws.close: params required: %w", err)
		}
		h.closeSocket(p.Socket)
		return nil, nil
	case "ws.pong":
		var p struct {
			Socket int `json:"socket"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("ws.pong: params required: %w", err)
		}
		h.pong(p.Socket)
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown rpc method: %s", method)
	}
}

// handleNotify correlates $/cancelRequest with the request it names. The lsp
// read loop delivers notifications without an id, so the id travels in the
// request context (lsp.RequestIDFromContext).
func (h *wsHost) handleNotify(method string, params json.RawMessage) {
	if method != "$/cancelRequest" || h == nil {
		return
	}
	var p struct {
		ID *int64 `json:"id"`
	}
	if json.Unmarshal(params, &p) != nil || p.ID == nil {
		return
	}
	if cancel, ok := h.cancels.Load(*p.ID); ok {
		cancel.(context.CancelFunc)()
	}
}

func (h *wsHost) send(id int, data string) {
	if h == nil {
		return
	}
	s := h.socket(id)
	if s == nil {
		return
	}
	select {
	case s.inbound <- []byte(data):
	case <-s.done:
	}
}

func (h *wsHost) closeSocket(id int) {
	if s := h.socket(id); s != nil {
		_ = s.Close()
	}
}

func (h *wsHost) pong(id int) {
	if s := h.socket(id); s != nil {
		s.pong("")
	}
}

func (h *wsHost) socket(id int) *stdioSocket {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sockets[id]
}

func (h *wsHost) setConn(conn *lsp.Conn) { h.conn.Store(conn) }

func (h *wsHost) getConn() *lsp.Conn { return h.conn.Load() }

func (h *wsHost) remove(id int) {
	h.mu.Lock()
	delete(h.sockets, id)
	h.mu.Unlock()
}

// closeAll ends every socket when the channel exits (EOF or shutdown), so no
// gateway goroutine outlives the process.
func (h *wsHost) closeAll() {
	if h == nil {
		return
	}
	h.lifeCancel()
	h.mu.Lock()
	sockets := make([]*stdioSocket, 0, len(h.sockets))
	for _, s := range h.sockets {
		sockets = append(sockets, s)
	}
	h.mu.Unlock()
	for _, s := range sockets {
		_ = s.Close()
	}
	// Pumps exit once they have drained their socket's last frames, so no
	// writer outlives the channel.
	h.pumps.Wait()
}

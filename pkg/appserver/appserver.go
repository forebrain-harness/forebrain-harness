package appserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/gateway"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

const (
	// DefaultMaxMessageBytes is 128 MiB: a 50 MiB attachment crosses as a
	// base64 frame of about 67 MiB, above the language-server default.
	DefaultMaxMessageBytes = 128 << 20
	// DefaultMaxOutboxBytes matches it on the way out: a 50 MiB download
	// answers as a base64 frame of about 67 MiB, which the language-server
	// outbox bound would refuse.
	DefaultMaxOutboxBytes = 128 << 20
	// DefaultWriteStallTimeout bounds one outgoing chunk. The host drains
	// stdout continuously, so a stalled chunk means the window is gone or hung;
	// ten minutes ends that case without punishing a slow but moving drain —
	// the timer restarts on every 16 KiB chunk, so a large download that keeps
	// streaming never trips it. This is deliberately "large", not off: a
	// process nobody can unblock must not park forever.
	DefaultWriteStallTimeout = 10 * time.Minute
)

// Options configures one app-server process.
type Options struct {
	// SessionSource names this surface. It is both the process session source
	// and the turn ID prefix; it never becomes fb_sessions.source.
	SessionSource string
	// PeerKind is the local-peer surface kind this process registers under.
	PeerKind string
	// MaxMessageBytes bounds one incoming message body. Zero keeps
	// DefaultMaxMessageBytes.
	MaxMessageBytes int
	// MaxOutboxBytes bounds what may wait for the host to read an answer. Zero
	// keeps DefaultMaxOutboxBytes.
	MaxOutboxBytes int
	// WriteStallTimeout bounds one outgoing chunk. Zero keeps
	// DefaultWriteStallTimeout (ten minutes, see its comment).
	WriteStallTimeout time.Duration
	// StepCards is the facts-first card renderer (tool.StepCardViews) the
	// composition edge injects (plan 521C); the tool-step notifications the
	// window's process renders read it through the environment. Nil keeps
	// every notification on its legacy renderer.
	StepCards tool.StepCardViews
}

func (o Options) sessionSource() string {
	if s := strings.TrimSpace(o.SessionSource); s != "" {
		return s
	}
	return memory.SessionSourceVSCode
}

func (o Options) peerKind() string {
	if s := strings.TrimSpace(o.PeerKind); s != "" {
		return s
	}
	return memory.SessionSourceVSCode
}

func (o Options) maxMessageBytes() int {
	if o.MaxMessageBytes > 0 {
		return o.MaxMessageBytes
	}
	return DefaultMaxMessageBytes
}

func (o Options) maxOutboxBytes() int {
	if o.MaxOutboxBytes > 0 {
		return o.MaxOutboxBytes
	}
	return DefaultMaxOutboxBytes
}

func (o Options) stallTimeout() time.Duration {
	if o.WriteStallTimeout > 0 {
		return o.WriteStallTimeout
	}
	return DefaultWriteStallTimeout
}

// Build opens the per-window core server and returns it with the HTTP handler
// its REST routes are mounted on. The caller owns the core and must Close it.
//
// The configuration is the explicit Phase 1 contract: uploads on (the composer
// attaches files), channels and telemetry off (they belong to the manual
// network gateway), no launch project (one window serves many projects),
// terminal replica kind (this process forwards nothing), and no standing work
// (no cron scheduler ever starts here).
func Build(ctx context.Context, opts Options) (*gateway.CoreServer, http.Handler, error) {
	source := opts.sessionSource()
	core, err := gateway.BuildCoreServer(ctx, gateway.CoreOptions{
		OpenOptions: process.OpenOptions{
			EnableUploads:     true,
			EnableChannels:    false,
			EnableTelemetry:   false,
			EnableApprovalTTL: false,
			NoLaunchProject:   true,
			SessionSource:     source,
			ReplicaKind:       state.RunOwnerKindTerminal,
			StepCards:         opts.StepCards,
		},
		TurnSessionSource:  source,
		RunSurface:         turn.SurfaceVSCode,
		ExecutorLabel:      source,
		PeerKind:           opts.peerKind(),
		EnableStandingWork: false,
		FailOnRequiredMCP:  false,
	})
	if err != nil {
		return nil, nil, err
	}
	srv := gateway.NewRestServer("")
	core.Server.AttachREST(srv)
	return core, srv.Handler, nil
}

// Serve builds the per-window core and serves the stdio channel until the
// context is cancelled or the peer closes its input. Both are normal exits:
// the host starts a fresh process either way.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	core, handler, err := Build(ctx, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	// The window registers as a local peer (owner 2026-12-08: the VS Code
	// extension and the terminal must see each other): its record names the
	// conversation the page is bound to, so a terminal in the same tree lists
	// it and peer_send reaches it; before any conversation is bound the record
	// lists nobody. Close stops the service again, idempotently.
	stopPeers := core.Env.StartPeers(ctx, core.Server.PeerSurface(opts.peerKind(), turn.SurfaceVSCode))
	defer stopPeers()
	// The browser bridge (plan 547): this window's socket and record, which
	// the native-messaging host Chrome starts dials.
	stopBrowser := core.Env.StartBrowser(ctx, "app-server")
	defer stopBrowser()
	return serveChannel(ctx, in, out, handler, core.Server, opts)
}

// ServeHandler serves one JSON-RPC channel over in/out, dispatching every
// request against handler. It returns nil when the peer closed its input or
// ctx was cancelled, and the connection's error otherwise.
//
// It carries no chat server (chat is nil), so ws.* methods are refused; callers
// that need them run through Serve, which builds the per-window core.
func ServeHandler(ctx context.Context, in io.Reader, out io.Writer, handler http.Handler, opts Options) error {
	return serveChannel(ctx, in, out, handler, nil, opts)
}

func serveChannel(ctx context.Context, in io.Reader, out io.Writer, handler http.Handler, chat chatServer, opts Options) error {
	return serveChannelWithHost(ctx, in, out, handler, newWSHost(chat), opts)
}

func serveChannelWithHost(ctx context.Context, in io.Reader, out io.Writer, handler http.Handler, host *wsHost, opts Options) error {
	conn := lsp.NewConn(in, out, lsp.ConnOptions{
		OnRequest: func(parent context.Context, method string, params json.RawMessage) (any, error) {
			reqCtx, cancel := context.WithCancel(parent)
			defer cancel()
			if id, ok := lsp.RequestIDFromContext(parent); ok {
				host.cancels.Store(id, cancel)
				defer host.cancels.Delete(id)
			}
			return host.dispatch(reqCtx, handler, method, params)
		},
		OnNotify:          host.handleNotify,
		MaxMessageBytes:   opts.maxMessageBytes(),
		MaxOutboxBytes:    opts.maxOutboxBytes(),
		WriteStallTimeout: opts.stallTimeout(),
	})
	host.setConn(conn)
	// LIFO: closeAll runs while the channel is still writable, so the last
	// ws.state of every socket reaches the host; closing the channel then ends
	// the pumps.
	defer conn.Close()
	defer host.closeAll()
	select {
	case <-ctx.Done():
		return nil
	case <-conn.Done():
		if err := conn.Err(); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		return nil
	}
}

// DispatchRPC answers one host request. Phase 1 carries the webview's HTTP
// proxy; later phases add the chat socket operations beside it.
func DispatchRPC(ctx context.Context, handler http.Handler, method string, params json.RawMessage) (any, error) {
	switch method {
	case "http":
		return dispatchHTTPRPC(ctx, handler, params)
	default:
		return nil, fmt.Errorf("unknown rpc method: %s", method)
	}
}

// Response is what Dispatch read back from the router.
type Response struct {
	Status     int
	StatusText string
	Headers    http.Header
	Body       []byte
}

// Dispatch answers one HTTP request against handler: it synthesises the
// request the host would have sent and records what the router wrote. Tests
// drive this directly; the RPC layer only decodes and encodes around it.
func Dispatch(ctx context.Context, handler http.Handler, method, path string, headers http.Header, body []byte) (Response, error) {
	if handler == nil {
		return Response{}, errors.New("appserver: nil handler")
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if !allowedVerb(method) {
		return Response{}, fmt.Errorf("appserver: method %s is not allowed", method)
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/api/") {
		return Response{}, fmt.Errorf("appserver: %s is not an API path (expected /api/…)", path)
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://app-server"+path, reader)
	if err != nil {
		return Response{}, err
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	result := rec.Result()
	statusText := strings.TrimPrefix(result.Status, fmt.Sprintf("%d ", result.StatusCode))
	if statusText == result.Status {
		statusText = http.StatusText(result.StatusCode)
	}
	return Response{
		Status:     result.StatusCode,
		StatusText: statusText,
		Headers:    result.Header,
		Body:       rec.Body.Bytes(),
	}, nil
}

func allowedVerb(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead, http.MethodPatch:
		return true
	default:
		return false
	}
}

// dispatchHTTPRPC decodes the host's http parameters and re-encodes the answer
// as JSON: a text body crosses verbatim, a binary one as base64.
func dispatchHTTPRPC(ctx context.Context, handler http.Handler, params json.RawMessage) (any, error) {
	var req struct {
		Method     string            `json:"method"`
		Path       string            `json:"path"`
		Headers    map[string]string `json:"headers"`
		Body       *string           `json:"body"`
		Binary     bool              `json:"binary"`
		BodyBase64 bool              `json:"bodyBase64"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("http: params required: %w", err)
	}
	var body []byte
	if req.Body != nil && *req.Body != "" {
		if req.BodyBase64 {
			decoded, err := base64.StdEncoding.DecodeString(*req.Body)
			if err != nil {
				return nil, fmt.Errorf("http: body is not base64: %w", err)
			}
			body = decoded
		} else {
			body = []byte(*req.Body)
		}
	}
	headers := make(http.Header, len(req.Headers))
	for name, value := range req.Headers {
		headers.Set(name, value)
	}
	resp, err := Dispatch(ctx, handler, req.Method, req.Path, headers, body)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"status":     resp.Status,
		"statusText": resp.StatusText,
		"headers":    allowlistedHeaders(resp.Headers),
	}
	if req.Binary {
		out["body"] = base64.StdEncoding.EncodeToString(resp.Body)
	} else {
		out["body"] = string(resp.Body)
	}
	return out, nil
}

// allowlistedHeaders keeps the three headers a page reads, mirroring the
// webview's own RESPONSE_HEADER_ALLOWLIST.
func allowlistedHeaders(in http.Header) map[string]string {
	out := map[string]string{}
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Disposition"} {
		if v := in.Get(name); v != "" {
			out[name] = v
		}
	}
	return out
}

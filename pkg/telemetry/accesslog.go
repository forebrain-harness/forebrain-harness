// The access-log middleware: one record per answered request, shared by every
// HTTP server in the process.
package telemetry

import (
	"bufio"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// AccessLogMiddleware reports every request the handler it wraps answers, one
// record each, with nginx access-log semantics: method, target, status,
// duration, bytes and remote address. It is meant to sit outermost in a server's
// chain, so nothing is skipped — including the rate limiter's own rejections and
// a hijacked websocket upgrade (reported as 101) — and it reports a panicking
// request at Error level with the panic value before letting the panic continue.
//
// Only the request target is recorded, never a query string: a query is free
// text from the caller and routinely carries credentials. The target is the
// path, or the authority for the forms a forward proxy sees (CONNECT and
// absolute-URI requests), which have no path.
//
// The remote address is ClientIP's: the direct TCP peer, so a caller cannot
// name itself through X-Forwarded-For. A server that sits behind a proxy it
// trusts uses AccessLogMiddlewareWithClientIP with its own resolver.
func AccessLogMiddleware(next http.Handler) http.Handler {
	return AccessLogMiddlewareWithClientIP(next, ClientIP)
}

// AccessLogMiddlewareWithClientIP is AccessLogMiddleware with the client-IP
// rule supplied by the caller: the gateway passes the resolver it builds once
// per chain from the configured trusted proxies, so the access log, the rate
// limiter and the sign-in rejection log all attribute a request the same way.
func AccessLogMiddlewareWithClientIP(next http.Handler, clientIP func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		// The record is written from a defer so a panicking handler still leaves
		// one: a request that crashed an endpoint is the request an operator most
		// needs to see, and it is the one an emit-on-return path loses. The panic
		// is read with recover() only to name it in the record and is then
		// re-panicked, so net/http still closes the connection and keeps serving
		// exactly as it would have.
		defer func() {
			recovered := recover()
			if recovered != nil {
				rec.panicked = true
			}
			status := rec.status()
			attrs := []any{
				// The one reserved attribute: 284's slog adapter promotes it into
				// the record's kind, so an access record is kind=http and never
				// mistaken for the engine's own log line.
				"kind", "http",
				"method", r.Method,
				// The target alone: a query string is free text from the caller and
				// routinely carries credentials. The field keeps the name "path"
				// even when it carries an authority instead, because the field
				// name is part of the shipped format.
				"path", requestTarget(r),
				"status", status,
				"duration", formatAccessDuration(time.Since(start)),
				// The same time as a number, so a surface that draws durations
				// the way the product draws them (the web's log table) reads
				// this row like every other row instead of parsing the string
				// above.
				"dur_ms", time.Since(start).Milliseconds(),
				"bytes", rec.written,
				"remote", clientIP(r),
			}
			if recovered != nil {
				slog.Error("request panicked", append(attrs, "panic", recovered)...)
				panic(recovered)
			}
			slog.Log(r.Context(), accessLogLevel(r.Method, status), "request", attrs...)
		}()
		next.ServeHTTP(rec, r)
	})
}

// accessLogLevel says how loudly one answered request is worth reporting.
//
// Opening a session in the web interface is a dozen successful GETs and a
// heartbeat is one every few seconds; at INFO they drown the INFO that
// mattered. So a success nobody has to act on — a read — is DEBUG, while a
// success that changed something stays INFO. A failure always keeps its level.
func accessLogLevel(method string, status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	case method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions:
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

// requestTarget is what the record reports for a request. An origin server's
// requests always have a path; a forward proxy sees CONNECT and absolute-URI
// forms whose path is empty and whose authority is the interesting part.
func requestTarget(r *http.Request) string {
	if r.URL == nil {
		return ""
	}
	if r.URL.Path != "" {
		return r.URL.Path
	}
	return r.URL.Host
}

// statusRecorder remembers what a handler answered, since net/http gives no
// way to ask afterwards. It keeps the wrapped writer's own capabilities
// reachable: the websocket upgrade hijacks the connection, and a streaming
// handler flushes.
type statusRecorder struct {
	http.ResponseWriter
	code     int
	written  int64
	hijacked bool
	// panicked records that the handler crashed before a response was sent; the
	// access log reports 500 for it rather than the 200 an untouched recorder
	// would imply, because that is the outcome the client experienced.
	panicked bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.written += int64(n)
	return n, err
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := h.Hijack()
	if err == nil {
		r.hijacked = true
	}
	return conn, rw, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// status is what the access log reports. A handler that wrote nothing still
// answered 200, and a hijacked connection is no longer an HTTP response at
// all — the rule reports 101, the status a websocket upgrade answers. A
// handler that panicked before writing anything answered nothing.
func (r *statusRecorder) status() int {
	if r.hijacked {
		return http.StatusSwitchingProtocols
	}
	if r.panicked && r.code == 0 {
		return http.StatusInternalServerError
	}
	if r.code == 0 {
		return http.StatusOK
	}
	return r.code
}

// formatAccessDuration renders a request's duration the way an operator scans
// it: milliseconds below a second, seconds above.
func formatAccessDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

// ClientIPResolver names the client of an HTTP request from a fixed set of
// trusted proxies. The zero value trusts nobody, which is the default: the
// client is the direct TCP peer and X-Forwarded-For is ignored, because the
// caller writes that header. Only when the direct peer matches a configured
// proxy is the first X-Forwarded-For entry — the address that made the hop the
// proxy saw — taken as the client.
type ClientIPResolver struct {
	trusted []netip.Prefix
}

// NewClientIPResolver parses the configured trusted proxies once, for the whole
// life of an HTTP chain: each entry is an IP literal or a CIDR prefix, matched
// against the direct peer. Host names are refused rather than resolved: a DNS
// answer can change under a running process, so a name is not a trust boundary
// it can hold still for. An invalid entry fails the call and names its slot in
// gateway.trusted_proxies, so a typo stops the gateway before it listens
// instead of silently leaving it trusting something other than what the
// operator wrote.
func NewClientIPResolver(trustedProxies []string) (ClientIPResolver, error) {
	var r ClientIPResolver
	for i, raw := range trustedProxies {
		entry := strings.TrimSpace(raw)
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return ClientIPResolver{}, fmt.Errorf("gateway.trusted_proxies[%d]: %q is not an IP address or CIDR prefix", i, raw)
			}
			r.trusted = append(r.trusted, canonicalPrefix(prefix))
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return ClientIPResolver{}, fmt.Errorf("gateway.trusted_proxies[%d]: %q is not an IP address or CIDR prefix", i, raw)
		}
		addr = addr.Unmap()
		r.trusted = append(r.trusted, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return r, nil
}

// canonicalPrefix reduces a prefix to its network address, and an IPv4-mapped
// IPv6 prefix covering only IPv4 addresses to the IPv4 prefix it stands for.
func canonicalPrefix(p netip.Prefix) netip.Prefix {
	p = p.Masked()
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked()
	}
	return p
}

// ClientIP is who a request came from, for the access log's "remote" field and
// any limiter that keys on the caller.
//
// The direct peer is the caller unless it is one of the configured trusted
// proxies. Only then is the first X-Forwarded-For entry believed, and a trusted
// proxy that appends rather than replaces the header must sanitize the entries
// the client sent: a caller-written first entry would otherwise be taken at
// face value. A RemoteAddr that names no IP is never trusted for the header and
// is returned as-is rather than dropped.
func (r ClientIPResolver) ClientIP(req *http.Request) string {
	if req == nil {
		return ""
	}
	remote := strings.TrimSpace(req.RemoteAddr)
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		// A bare address — a test's request, or a server that set RemoteAddr
		// without a port — is still the direct peer.
		host = remote
	}
	addr, parseErr := netip.ParseAddr(strings.Trim(host, "[]"))
	if parseErr != nil {
		return host
	}
	addr = addr.Unmap().WithZone("")
	if r.trusts(addr) {
		if forwarded := firstForwardedFor(req); forwarded != "" {
			return forwarded
		}
	}
	return host
}

// trusts reports whether addr is one of the configured proxies.
func (r ClientIPResolver) trusts(addr netip.Addr) bool {
	for _, prefix := range r.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// firstForwardedFor is the first X-Forwarded-For entry, trimmed: the address
// that made the hop the proxy saw.
func firstForwardedFor(r *http.Request) string {
	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		return ""
	}
	return strings.TrimSpace(strings.Split(xff, ",")[0])
}

// ClientIP is the zero-trust resolver's answer: the host of RemoteAddr without
// its port, never an X-Forwarded-For the caller supplied.
func ClientIP(r *http.Request) string {
	return ClientIPResolver{}.ClientIP(r)
}

// SlogErrorLog routes an HTTP server's own error reports — a panicking
// handler's stack, TLS handshake failures, a superfluous WriteHeader — through
// slog, so they reach the console and the log files instead of the standard
// library's raw stderr.
func SlogErrorLog() *log.Logger {
	return slog.NewLogLogger(slog.Default().Handler(), slog.LevelError)
}

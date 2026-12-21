// The per-process browser service: the endpoint a host relay dials, the
// connections it keeps, the requests routed to the extension that answers
// them, and the registration record that makes the process findable.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

const (
	// defaultTimeout bounds what the extension gets for one call when the
	// caller names none.
	defaultTimeout = 15 * time.Second
	// MaxTimeoutTime bounds a call's timeout: a handover may wait for the
	// user to sign in (up to 170s), which is the longest thing the extension
	// does.
	MaxTimeoutMs = 180000
	// keepAliveInterval is how often the harness pings a host connection.
	keepAliveInterval = 30 * time.Second
	// keepAliveTimeout closes a connection a host has stopped answering on.
	keepAliveTimeout = 60 * time.Second
)

// Options configures one process's browser service.
type Options struct {
	// Home is the forebrain home; the endpoint and record live in
	// <Home>/run/browser.
	Home string
	// Surface is "tui", "gateway" or "app-server".
	Surface string
	// Version is the forebrain version this process reports to the extension.
	Version string
}

// ConnInfo is one connected extension, as Status reports it.
type ConnInfo struct {
	ExtensionInfo
	// Since is when the connection was made.
	Since time.Time `json:"since"`
}

// ServiceStatus is the service's own report: what the browser tool's `status`
// action shows the model and what a status panel reads. (The installer's own
// Status function reports the install, so the two names are kept apart.)
type ServiceStatus struct {
	Listening   bool       `json:"listening"`
	Endpoint    string     `json:"endpoint"`
	PID         int        `json:"pid"`
	Connections []ConnInfo `json:"connections"`
}

// serviceConn is one host relay connection and the extension behind it.
type serviceConn struct {
	conn  net.Conn
	write sync.Mutex
	since time.Time
	// seen is the last moment anything was read from the host, in Unix
	// nanoseconds; the keep-alive closes a connection that stopped answering.
	seen atomic.Int64

	// info is the extension this connection last said it is; guarded by the
	// service's mutex.
	info ExtensionInfo
}

// writeOne serializes writes to one connection: a hello_ack and a request (or
// a ping) may be written from different goroutines.
func (c *serviceConn) writeOne(v any) error {
	c.write.Lock()
	defer c.write.Unlock()
	return Encode(c.conn, v)
}

// pendingCall is one request waiting for its response.
type pendingCall struct {
	ch   chan Response
	conn *serviceConn
}

// Service is one process's end of the browser bridge.
type Service struct {
	opt      Options
	listener Listener
	dir      string
	rec      Record
	record   string
	cwd      string
	pid      int

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	conns   map[*serviceConn]struct{}
	pending map[string]*pendingCall
	closed  bool

	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
	wg        sync.WaitGroup
}

// Start builds this process's browser service: it listens on the home's
// run/browser endpoint, writes the registration record, and starts accepting
// host relays. Cancelling ctx or calling Close tears it down.
func Start(ctx context.Context, opt Options) (*Service, error) {
	home := strings.TrimSpace(opt.Home)
	if home == "" {
		return nil, errors.New("browser: home is required")
	}
	dir := RecordsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// What a crashed process left behind: a record whose process is gone, or
	// a socket nobody listens on.
	removeStaleFiles(dir)

	pid := os.Getpid()
	token := ""
	if runtime.GOOS == "windows" {
		token = uuid.NewString()
	}
	listener, err := Listen(dir, pid, token)
	if err != nil {
		return nil, err
	}
	cwd, _ := os.Getwd()
	startedAt := ProcessStart(pid)
	if startedAt == 0 {
		// This platform cannot time a process (or refused to): the record
		// carries the wall clock instead, and the comparison is skipped for it.
		startedAt = time.Now().UnixMilli()
	}
	rec := Record{
		PID:       int64(pid),
		StartedAt: startedAt,
		Endpoint:  listener.Addr(),
		Token:     token,
		Version:   strings.TrimSpace(opt.Version),
		CWD:       cwd,
		Surface:   strings.TrimSpace(opt.Surface),
	}
	recordPath, err := WriteRecord(dir, rec)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	svcCtx, cancel := context.WithCancel(context.Background())
	s := &Service{
		opt:      opt,
		listener: listener,
		dir:      dir,
		rec:      rec,
		record:   recordPath,
		cwd:      cwd,
		pid:      pid,
		ctx:      svcCtx,
		cancel:   cancel,
		conns:    map[*serviceConn]struct{}{},
		pending:  map[string]*pendingCall{},
		done:     make(chan struct{}),
	}
	s.wg.Add(2)
	go s.acceptLoop()
	go s.keepAliveLoop()
	// A cancelled parent context ends the service: the surfaces pass the
	// process's own context, so this is the same shutdown Close performs.
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = s.Close()
			case <-s.done:
			}
		}()
	}
	return s, nil
}

// acceptLoop takes host connections until the listener closes.
func (s *Service) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				slog.Warn("browser bridge accept stopped", "err", err)
			}
			return
		}
		c := &serviceConn{conn: conn, since: time.Now()}
		c.seen.Store(time.Now().UnixNano())
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serveConn(c)
	}
}

// serveConn reads frames from one host relay until the connection ends.
func (s *Service) serveConn(c *serviceConn) {
	defer s.wg.Done()
	defer s.dropConn(c)
	reader := bufio.NewReader(c.conn)
	for {
		msg, err := Decode(reader)
		if err != nil {
			return
		}
		c.seen.Store(time.Now().UnixNano())
		switch FrameType(msg) {
		case "host":
			// The host's own hello carries its version; nothing here needs it
			// beyond the log line a failure would write.
		case "hello":
			hello, err := FrameInto[Hello](msg)
			if err != nil {
				slog.Warn("browser bridge: invalid hello", "err", err)
				continue
			}
			s.trackExtension(c, hello.Extension)
			ack := HelloAck{
				Type:     "hello_ack",
				Protocol: ProtocolVersion,
				Harness: HarnessInfo{
					Version: strings.TrimSpace(s.opt.Version),
					PID:     s.pid,
					CWD:     s.cwd,
					Surface: strings.TrimSpace(s.opt.Surface),
				},
			}
			if err := c.writeOne(ack); err != nil {
				return
			}
		case "response":
			resp, err := FrameInto[Response](msg)
			if err != nil {
				slog.Warn("browser bridge: invalid response", "err", err)
				continue
			}
			s.deliver(resp)
		case "ping":
			if err := c.writeOne(Ping{Type: "pong"}); err != nil {
				return
			}
		case "pong":
			// Keep-alive only.
		case "bye":
			// Chrome closed the host's stdin: this connection is over and
			// everything waiting on it fails as not connected.
			s.failConnPending(c, s.notConnected(nil, ""))
			return
		}
	}
}

// trackExtension records the extension a connection announced. A second
// connection from the same profile and extension replaces the first: Chrome
// restarted the host, and the old connection is a ghost.
func (s *Service) trackExtension(c *serviceConn, info ExtensionInfo) {
	var stale []*serviceConn
	s.mu.Lock()
	for other := range s.conns {
		if other == c {
			continue
		}
		if other.info.Profile == info.Profile && other.info.ID == info.ID {
			stale = append(stale, other)
		}
	}
	c.info = info
	s.mu.Unlock()
	for _, other := range stale {
		_ = other.conn.Close()
	}
}

// deliver hands a response to the call waiting for it. A response nobody waits
// for is a late answer to a timed-out call.
func (s *Service) deliver(resp Response) {
	s.mu.Lock()
	call, ok := s.pending[resp.ID]
	if ok {
		delete(s.pending, resp.ID)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	call.ch <- resp
}

// dropConn removes a connection and fails every call waiting on it as not
// connected: the extension is gone, and a call that waits for a timeout would
// only stall the model.
func (s *Service) dropConn(c *serviceConn) {
	_ = c.conn.Close()
	s.mu.Lock()
	delete(s.conns, c)
	var waiting []*pendingCall
	for id, call := range s.pending {
		if call.conn == c {
			waiting = append(waiting, call)
			delete(s.pending, id)
		}
	}
	s.mu.Unlock()
	for _, call := range waiting {
		call.ch <- Response{Type: "response", OK: false, Error: s.notConnected(nil, "")}
	}
}

// failConnPending fails only the calls waiting on c, leaving the connection's
// own teardown to serveConn's defer.
func (s *Service) failConnPending(c *serviceConn, err *Error) {
	s.mu.Lock()
	var waiting []*pendingCall
	for id, call := range s.pending {
		if call.conn == c {
			waiting = append(waiting, call)
			delete(s.pending, id)
		}
	}
	s.mu.Unlock()
	for _, call := range waiting {
		call.ch <- Response{Type: "response", OK: false, Error: err}
	}
}

// keepAliveLoop pings every connection on the keep-alive interval and closes
// one that has been silent for longer than keepAliveTimeout.
func (s *Service) keepAliveLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(keepAliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.mu.Lock()
			conns := make([]*serviceConn, 0, len(s.conns))
			for c := range s.conns {
				conns = append(conns, c)
			}
			s.mu.Unlock()
			now := time.Now()
			for _, c := range conns {
				if now.Sub(time.Unix(0, c.seen.Load())) > keepAliveTimeout {
					_ = c.conn.Close()
					continue
				}
				if err := c.writeOne(Ping{Type: "ping"}); err != nil {
					_ = c.conn.Close()
				}
			}
		}
	}
}

// Status reports whether the service is listening and which extensions are
// connected.
func (s *Service) Status() ServiceStatus {
	if s == nil {
		return ServiceStatus{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ServiceStatus{
		Listening: !s.closed,
		Endpoint:  s.rec.Endpoint,
		PID:       s.pid,
	}
	for c := range s.conns {
		out.Connections = append(out.Connections, ConnInfo{ExtensionInfo: c.info, Since: c.since})
	}
	sort.Slice(out.Connections, func(i, j int) bool {
		if out.Connections[i].Profile != out.Connections[j].Profile {
			return out.Connections[i].Profile < out.Connections[j].Profile
		}
		return out.Connections[i].ID < out.Connections[j].ID
	})
	return out
}

// notConnected is the error every "no extension answered" path returns. The
// message is the same whichever way the connection could not be chosen — the
// model reads it verbatim — and the hint carries what differs: how to install
// the extension when nothing is connected, which profiles are connected when
// the selection was ambiguous.
func (s *Service) notConnected(profiles []string, want string) *Error {
	message := NotConnectedMessage(s.home())
	hint := ""
	switch {
	case len(profiles) == 0:
		hint = "no browser extension is connected to this process: run `forebrain browser install`, load the extension in chrome://extensions, then call again"
	case want != "":
		hint = fmt.Sprintf("profile %q is not connected; connected profiles: %s — pass `profile` or set agents.defaults.browser.profile", want, strings.Join(profiles, ", "))
	default:
		hint = fmt.Sprintf("several Chrome profiles are connected (%s) — pass `profile` or set agents.defaults.browser.profile", strings.Join(profiles, ", "))
	}
	return &Error{Code: ErrNotConnected, Message: message, Hint: hint}
}

func (s *Service) home() string {
	if s != nil {
		return strings.TrimSpace(s.opt.Home)
	}
	return ""
}

// pickConn chooses the connection a call goes to: the named profile's, or the
// only one there is.
func (s *Service) pickConn(profile string) (*serviceConn, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conns := make([]*serviceConn, 0, len(s.conns))
	seenProfile := map[string]bool{}
	var profiles []string
	for c := range s.conns {
		conns = append(conns, c)
		name := strings.TrimSpace(c.info.Profile)
		if name == "" {
			name = "default"
		}
		if !seenProfile[name] {
			seenProfile[name] = true
			profiles = append(profiles, name)
		}
	}
	sort.Strings(profiles)
	if len(conns) == 0 {
		return nil, s.notConnected(nil, profile)
	}
	if profile != "" {
		for _, c := range conns {
			if strings.EqualFold(strings.TrimSpace(c.info.Profile), profile) {
				return c, nil
			}
		}
		return nil, s.notConnected(profiles, profile)
	}
	if len(conns) == 1 {
		return conns[0], nil
	}
	return nil, s.notConnected(profiles, "")
}

// NotConnectedMessage is the sentence every "the extension is not connected"
// answer carries, whichever end produced it (plan 547): the host relay, the
// tool layer on a Runner with no bridge at all, and the service. home may be
// empty when the caller does not know it, and the extension directory is then
// named generically.
func NotConnectedMessage(home string) string {
	dir := "<home>/browser-extension"
	if h := strings.TrimSpace(home); h != "" {
		dir = filepath.Join(h, "browser-extension")
	}
	return fmt.Sprintf("browser extension not connected to this forebrain process: run `forebrain browser install`, load %s in chrome://extensions (Developer mode → Load unpacked), then retry", dir)
}

// Call sends one request to the extension and waits for its answer. The
// request's ID and timeout are filled in here; a nil or closed service answers
// NOT_CONNECTED.
func (s *Service) Call(ctx context.Context, req Request) (json.RawMessage, error) {
	if s == nil {
		return nil, &Error{Code: ErrNotConnected, Message: "browser extension not connected to this forebrain process: run `forebrain browser install`"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.Tool) == "" {
		return nil, &Error{Code: ErrInvalidParams, Message: "a browser request needs a tool name"}
	}
	conn, cerr := s.pickConn(strings.TrimSpace(req.Profile))
	if cerr != nil {
		return nil, cerr
	}

	req.Type = "request"
	if strings.TrimSpace(req.ID) == "" {
		req.ID = uuid.NewString()
	}
	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = int(defaultTimeout / time.Millisecond)
	}
	if timeoutMs > MaxTimeoutMs {
		timeoutMs = MaxTimeoutMs
	}
	req.TimeoutMs = timeoutMs

	call := &pendingCall{ch: make(chan Response, 1), conn: conn}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, s.notConnected(nil, req.Profile)
	}
	s.pending[req.ID] = call
	s.mu.Unlock()
	cleanup := func() {
		s.mu.Lock()
		if current, ok := s.pending[req.ID]; ok && current == call {
			delete(s.pending, req.ID)
		}
		s.mu.Unlock()
	}
	if err := conn.writeOne(req); err != nil {
		cleanup()
		_ = conn.conn.Close()
		return nil, s.notConnected(nil, req.Profile)
	}

	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case resp := <-call.ch:
		cleanup()
		if resp.OK {
			return resp.Result, nil
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return nil, &Error{Code: ErrInternal, Message: "the browser extension answered without a result or an error"}
	case <-timer.C:
		cleanup()
		return nil, &Error{Code: ErrTimeout, Message: fmt.Sprintf("the browser extension did not answer %s within %dms", req.Tool, timeoutMs)}
	case <-ctx.Done():
		cleanup()
		return nil, &Error{Code: ErrTimeout, Message: fmt.Sprintf("the browser call %s was cancelled: %v", req.Tool, ctx.Err())}
	case <-s.done:
		cleanup()
		return nil, s.notConnected(nil, req.Profile)
	}
}

// Close stops listening, drops every connection, fails everything still
// waiting, and removes the record and the socket. It is idempotent: the
// surface's stop and the environment's own close both call it.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.done)
		s.mu.Lock()
		s.closed = true
		conns := make([]*serviceConn, 0, len(s.conns))
		for c := range s.conns {
			conns = append(conns, c)
		}
		s.conns = map[*serviceConn]struct{}{}
		waiting := make([]*pendingCall, 0, len(s.pending))
		for id, call := range s.pending {
			waiting = append(waiting, call)
			delete(s.pending, id)
		}
		s.mu.Unlock()

		s.closeErr = s.listener.Close()
		for _, c := range conns {
			_ = c.conn.Close()
		}
		for _, call := range waiting {
			call.ch <- Response{Type: "response", OK: false, Error: s.notConnected(nil, "")}
		}
		if strings.TrimSpace(s.record) != "" {
			if err := os.Remove(s.record); err != nil && !errors.Is(err, os.ErrNotExist) && s.closeErr == nil {
				s.closeErr = err
			}
		}
	})
	return s.closeErr
}

// The native-messaging host relay: the process Chrome starts when the
// extension calls chrome.runtime.connectNative. It is a pure relay — it scans
// the home's run/browser record directory every two seconds, connects to every
// live harness process, forwards the extension's hello to all of them, routes
// each harness's request to Chrome, and writes the extension's response back to
// the harness that sent it. Its stdout carries protocol frames and nothing
// else; every log line goes to stderr.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// HomeMarkerName is the file the installer writes beside the host link: the
// absolute forebrain home this link belongs to. Chrome starts the host with a
// GUI environment, which carries no FOREBRAIN_HOME, so the marker is how the
// host finds the records it must scan.
const HomeMarkerName = "forebrain-browser-home"

// hostScanInterval is how often the host looks for harness processes that
// appeared since the last look. A variable so a test does not wait two
// seconds a scan.
var hostScanInterval = 2 * time.Second

// HostOptions configures one host run.
type HostOptions struct {
	// Home is the forebrain home whose run/browser records the host dials.
	Home string
	// Version is the forebrain version the host hello reports.
	Version string
	// Origin is argv[1]: the calling extension's origin, as Chrome passes it.
	Origin string
}

// ResolveHome finds the forebrain home for a host started from linkPath (the
// host link Chrome launched). The marker file the installer writes beside the
// link wins, because Chrome starts the host from a GUI environment that has no
// FOREBRAIN_HOME; without a marker the environment variable and then
// ~/.forebrain are used, the same rule pkg/home.Root follows (which this
// package may not import).
func ResolveHome(linkPath string) (string, error) {
	if dir := strings.TrimSpace(filepath.Dir(strings.TrimSpace(linkPath))); linkPath != "" && dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, HomeMarkerName)); err == nil {
			if home := strings.TrimSpace(string(data)); home != "" {
				abs, absErr := filepath.Abs(home)
				if absErr != nil {
					return "", absErr
				}
				return abs, nil
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("FOREBRAIN_HOME")); v != "" {
		return filepath.Clean(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".forebrain"), nil
}

// hostHarness is one connected harness process.
type hostHarness struct {
	conn  io.ReadWriteCloser
	write sync.Mutex
}

func (h *hostHarness) writeOne(v any) error {
	h.write.Lock()
	defer h.write.Unlock()
	return Encode(h.conn, v)
}

func (h *hostHarness) writeLine(data []byte) error {
	h.write.Lock()
	defer h.write.Unlock()
	return writeRawLine(h.conn, data)
}

// hostRelay is the relay's state.
type hostRelay struct {
	opt HostOptions
	// out is Chrome's side of the native-messaging port.
	out     io.Writer
	outLock sync.Mutex

	mu         sync.Mutex
	harnesses  map[string]*hostHarness
	routes     map[string]*hostHarness
	lastHello  []byte
	helloAcked bool
}

// RunHost runs the native-messaging host relay over stdin/stdout until Chrome
// closes the port (stdin EOF) or ctx ends. stdout carries protocol frames only.
func RunHost(ctx context.Context, stdin io.Reader, stdout io.Writer, opt HostOptions) error {
	if stdin == nil || stdout == nil {
		return errors.New("browser: host needs stdin and stdout")
	}
	home := strings.TrimSpace(opt.Home)
	if home == "" {
		resolved, err := ResolveHome("")
		if err != nil {
			return err
		}
		home = resolved
		opt.Home = home
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	relay := &hostRelay{
		opt:       opt,
		out:       stdout,
		harnesses: map[string]*hostHarness{},
		routes:    map[string]*hostHarness{},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		relay.scanLoop(ctx)
	}()

	// A cancelled context must end the Chrome-side read too; closing stdin is
	// what unblocks it when it is a pipe or a file we own.
	if closer, ok := stdin.(io.Closer); ok {
		go func() {
			<-ctx.Done()
			_ = closer.Close()
		}()
	}

	relay.readChrome(ctx, stdin)
	cancel()
	relay.closeAll()
	wg.Wait()
	return nil
}

// writeRawLine writes one NDJSON frame exactly as it was received.
func writeRawLine(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	line := make([]byte, 0, len(data)+1)
	line = append(line, data...)
	line = append(line, '\n')
	_, err := w.Write(line)
	return err
}

// writeChrome writes one native-messaging frame to Chrome. Only this method
// touches Chrome's stdout.
func (r *hostRelay) writeChrome(data []byte) error {
	r.outLock.Lock()
	defer r.outLock.Unlock()
	return WriteNative(r.out, data)
}

// readChrome reads frames from the extension and forwards them.
func (r *hostRelay) readChrome(ctx context.Context, stdin io.Reader) {
	for {
		data, err := ReadNative(stdin)
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				slog.Warn("browser host: chrome port closed", "err", err)
			}
			return
		}
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(data, &msg); err != nil || msg == nil {
			slog.Warn("browser host: invalid frame from the extension", "err", err)
			continue
		}
		switch FrameType(msg) {
		case "hello":
			// A new extension hello starts a new ack cycle: each harness
			// answers hello_ack, and only the first is forwarded to Chrome.
			r.mu.Lock()
			r.lastHello = append([]byte(nil), data...)
			r.helloAcked = false
			harnesses := r.harnessListLocked()
			r.mu.Unlock()
			for _, h := range harnesses {
				if err := h.writeLine(data); err != nil {
					slog.Warn("browser host: forward hello failed", "err", err)
				}
			}
		case "response":
			resp, err := FrameInto[Response](msg)
			if err != nil {
				slog.Warn("browser host: invalid response from the extension", "err", err)
				continue
			}
			r.mu.Lock()
			target := r.routes[resp.ID]
			delete(r.routes, resp.ID)
			r.mu.Unlock()
			if target == nil {
				slog.Warn("browser host: response for an unknown request", "id", resp.ID)
				continue
			}
			if err := target.writeOne(resp); err != nil {
				slog.Warn("browser host: deliver response failed", "id", resp.ID, "err", err)
			}
		default:
			slog.Debug("browser host: ignoring frame from the extension", "type", FrameType(msg))
		}
	}
}

// harnessListLocked copies the connected harnesses; callers hold r.mu.
func (r *hostRelay) harnessListLocked() []*hostHarness {
	out := make([]*hostHarness, 0, len(r.harnesses))
	for _, h := range r.harnesses {
		out = append(out, h)
	}
	return out
}

// scanLoop looks for harness processes that appeared since the last look, and
// keeps the connections it already has.
func (r *hostRelay) scanLoop(ctx context.Context) {
	r.scan()
	ticker := time.NewTicker(hostScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.scan()
		}
	}
}

// scan dials every live record whose endpoint is not connected yet.
func (r *hostRelay) scan() {
	records, err := ReadRecords(RecordsDir(r.opt.Home))
	if err != nil {
		slog.Warn("browser host: scan records", "err", err)
		return
	}
	for _, rec := range records {
		endpoint := strings.TrimSpace(rec.Endpoint)
		if endpoint == "" {
			continue
		}
		r.mu.Lock()
		_, connected := r.harnesses[endpoint]
		r.mu.Unlock()
		if connected {
			continue
		}
		conn, err := DialEndpoint(rec)
		if err != nil {
			continue
		}
		h := &hostHarness{conn: conn}
		r.mu.Lock()
		r.harnesses[endpoint] = h
		lastHello := append([]byte(nil), r.lastHello...)
		r.mu.Unlock()
		if err := h.writeOne(HostHello{
			Type: "host", Protocol: ProtocolVersion, Host: HostLinkName, Version: r.opt.Version, PID: os.Getpid(),
		}); err != nil {
			r.dropHarness(endpoint, h)
			continue
		}
		// A harness that starts after Chrome is the common order (Chrome is
		// already running; the terminal is not): it has missed the extension's
		// hello, so the cached one is replayed and the harness answers
		// hello_ack like any other.
		if len(lastHello) > 0 {
			if err := h.writeLine(lastHello); err != nil {
				r.dropHarness(endpoint, h)
				continue
			}
		}
		go r.readHarness(endpoint, h)
	}
}

// readHarness reads frames from one harness process.
func (r *hostRelay) readHarness(endpoint string, h *hostHarness) {
	defer r.dropHarness(endpoint, h)
	reader := bufio.NewReader(h.conn)
	for {
		data, err := readLine(reader)
		if err != nil {
			return
		}
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(data, &msg); err != nil || msg == nil {
			slog.Warn("browser host: invalid frame from a harness", "err", err)
			continue
		}
		switch FrameType(msg) {
		case "hello_ack":
			r.mu.Lock()
			forward := !r.helloAcked
			if forward {
				r.helloAcked = true
			}
			r.mu.Unlock()
			if !forward {
				continue
			}
			if err := r.writeChrome(data); err != nil {
				slog.Warn("browser host: forward hello_ack failed", "err", err)
			}
		case "request":
			req, err := FrameInto[Request](msg)
			if err != nil {
				slog.Warn("browser host: invalid request from a harness", "err", err)
				continue
			}
			if len(data) > MaxChromeFrameBytes {
				// Chrome drops an oversized message and closes the port, so
				// the harness is told instead of the extension never hearing.
				_ = h.writeOne(Response{Type: "response", ID: req.ID, OK: false, Error: &Error{
					Code:    ErrInternal,
					Message: "request exceeds the native messaging 1 MiB limit",
				}})
				continue
			}
			r.mu.Lock()
			r.routes[req.ID] = h
			r.mu.Unlock()
			if err := r.writeChrome(data); err != nil {
				r.mu.Lock()
				delete(r.routes, req.ID)
				r.mu.Unlock()
				slog.Warn("browser host: forward request failed", "id", req.ID, "err", err)
			}
		case "ping":
			if err := h.writeOne(Ping{Type: "pong"}); err != nil {
				return
			}
		case "pong":
			// Keep-alive only.
		default:
			slog.Debug("browser host: ignoring frame from a harness", "type", FrameType(msg))
		}
	}
}

// readLine reads one NDJSON frame's bytes, without the newline.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > MaxFrameBytes+1 {
			return nil, ErrTooLarge
		}
		buf = append(buf, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			break
		}
		return nil, err
	}
	line := buf
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	if len(line) == 0 {
		return nil, errors.New("browser: empty frame")
	}
	return line, nil
}

// dropHarness removes a dead connection and forgets the routes that pointed at
// it.
func (r *hostRelay) dropHarness(endpoint string, h *hostHarness) {
	_ = h.conn.Close()
	r.mu.Lock()
	if current, ok := r.harnesses[endpoint]; ok && current == h {
		delete(r.harnesses, endpoint)
	}
	for id, target := range r.routes {
		if target == h {
			delete(r.routes, id)
		}
	}
	r.mu.Unlock()
}

// closeAll tells every harness Chrome closed the port (so it drops its side of
// the connection and fails what it was waiting for), then closes it.
func (r *hostRelay) closeAll() {
	r.mu.Lock()
	harnesses := r.harnessListLocked()
	r.harnesses = map[string]*hostHarness{}
	r.routes = map[string]*hostHarness{}
	r.mu.Unlock()
	for _, h := range harnesses {
		_ = h.writeOne(Ping{Type: "bye"})
		_ = h.conn.Close()
	}
}

// markerPath is where Install writes the home marker for linkPath.
func markerPath(linkPath string) string {
	return filepath.Join(filepath.Dir(linkPath), HomeMarkerName)
}

// writeHomeMarker writes the home marker file beside the host link.
func writeHomeMarker(linkPath, home string) (string, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	path := markerPath(linkPath)
	if err := os.WriteFile(path, []byte(abs+"\n"), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// browserErrorText formats a *Error for a log line.
func browserErrorText(err error) string {
	var browserErr *Error
	if errors.As(err, &browserErr) {
		return fmt.Sprintf("%s: %s", browserErr.Code, browserErr.Message)
	}
	return err.Error()
}

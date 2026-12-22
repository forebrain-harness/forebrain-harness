package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fastHostScan makes the host look for harnesses quickly instead of every two
// seconds.
func fastHostScan(t *testing.T) {
	t.Helper()
	old := hostScanInterval
	hostScanInterval = 20 * time.Millisecond
	t.Cleanup(func() { hostScanInterval = old })
}

// fakeChrome is both ends of Chrome's native-messaging port: hostIn is what
// the host reads as stdin, hostOut what it writes as stdout.
type fakeChrome struct {
	hostIn    net.Conn
	chromeIn  net.Conn
	hostOut   net.Conn
	chromeOut net.Conn
	br        *bufio.Reader
}

func newFakeChrome(t *testing.T) *fakeChrome {
	t.Helper()
	hostIn, chromeIn := net.Pipe()
	hostOut, chromeOut := net.Pipe()
	c := &fakeChrome{hostIn: hostIn, chromeIn: chromeIn, hostOut: hostOut, chromeOut: chromeOut, br: bufio.NewReader(chromeOut)}
	t.Cleanup(func() {
		_ = chromeIn.Close()
		_ = hostIn.Close()
		_ = hostOut.Close()
		_ = chromeOut.Close()
	})
	return c
}

func (c *fakeChrome) send(t *testing.T, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if err := WriteNative(c.chromeIn, data); err != nil {
		t.Fatalf("WriteNative: %v", err)
	}
}

func (c *fakeChrome) sendRaw(t *testing.T, data []byte) {
	t.Helper()
	if err := WriteNative(c.chromeIn, data); err != nil {
		t.Fatalf("WriteNative: %v", err)
	}
}

// read returns the next frame Chrome receives, or nil when nothing arrives in
// time.
func (c *fakeChrome) read(t *testing.T, wait time.Duration) map[string]json.RawMessage {
	t.Helper()
	_ = c.chromeOut.SetReadDeadline(time.Now().Add(wait))
	data, err := ReadNative(c.br)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		t.Fatalf("ReadNative: %v", err)
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("chrome frame is not JSON: %v (%s)", err, data)
	}
	return msg
}

// hostRun is one host relay running in the background of a test.
type hostRun struct {
	done chan struct{}
	err  error
}

// startHostRelay runs the host relay against chrome's pipes. Its cleanup
// closes Chrome's side and waits for the host to return, which is what makes
// restoring hostScanInterval afterwards race-free.
func startHostRelay(t *testing.T, home string, chrome *fakeChrome) *hostRun {
	t.Helper()
	run := &hostRun{done: make(chan struct{})}
	go func() {
		run.err = RunHost(context.Background(), chrome.hostIn, chrome.hostOut, HostOptions{
			Home:    home,
			Version: "test-version",
			Origin:  "chrome-extension://offdaengnilonmdlhojbjjcbnkgigaji/",
		})
		close(run.done)
	}()
	t.Cleanup(func() {
		_ = chrome.chromeIn.Close()
		select {
		case <-run.done:
		case <-time.After(3 * time.Second):
		}
	})
	return run
}

// rawHarness is a listener a test drives by hand, standing in for a harness
// process so the frames the host sends can be read verbatim.
type rawHarness struct {
	listener Listener
	conn     net.Conn
	br       *bufio.Reader
}

func newRawHarness(t *testing.T, recordsDir, name string) *rawHarness {
	t.Helper()
	listener, err := Listen(filepath.Join(recordsDir, "sock-"+name), os.Getpid(), "")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	rec := Record{
		PID: int64(os.Getpid()), StartedAt: ProcessStart(os.Getpid()),
		Endpoint: listener.Addr(), Version: "test", Surface: "tui",
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	path := filepath.Join(recordsDir, name+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(path)
		if listener != nil {
			_ = listener.Close()
		}
	})
	return &rawHarness{listener: listener}
}

func (h *rawHarness) accept(t *testing.T) {
	t.Helper()
	accepted := make(chan net.Conn, 1)
	errc := make(chan error, 1)
	go func() {
		conn, err := h.listener.Accept()
		if err != nil {
			errc <- err
			return
		}
		accepted <- conn
	}()
	select {
	case conn := <-accepted:
		h.conn = conn
		h.br = bufio.NewReader(conn)
		t.Cleanup(func() { _ = conn.Close() })
	case err := <-errc:
		t.Fatalf("Accept: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("the host did not dial the harness")
	}
}

func (h *rawHarness) read(t *testing.T, wait time.Duration) map[string]json.RawMessage {
	t.Helper()
	_ = h.conn.SetReadDeadline(time.Now().Add(wait))
	msg, err := Decode(h.br)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil
		}
		t.Fatalf("harness read: %v", err)
	}
	_ = h.conn.SetReadDeadline(time.Time{})
	return msg
}

func (h *rawHarness) send(t *testing.T, v any) {
	t.Helper()
	if err := Encode(h.conn, v); err != nil {
		t.Fatalf("harness write: %v", err)
	}
}

func TestHostReadsHomeFromMarker(t *testing.T) {
	dir := shortTempDir(t)
	linkPath := filepath.Join(dir, HostLinkName)
	want := filepath.Join(dir, "home-from-marker")
	if _, err := writeHomeMarker(linkPath, want); err != nil {
		t.Fatalf("writeHomeMarker: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, HomeMarkerName))
	if err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("marker mode = %o, want 600", mode)
	}
	got, err := ResolveHome(linkPath)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	if got != want {
		t.Fatalf("ResolveHome = %q, want the marker's %q", got, want)
	}
	// No marker beside the link: the environment decides, as pkg/home.Root does.
	envHome := filepath.Join(dir, "home-from-env")
	t.Setenv("FOREBRAIN_HOME", envHome)
	plainLink := filepath.Join(dir, "bin", HostLinkName)
	if got, err := ResolveHome(plainLink); err != nil || got != envHome {
		t.Fatalf("ResolveHome without a marker = %q, %v; want %q", got, err, envHome)
	}
}

// writeExtraRecord puts a record for an endpoint into dir under a name that is
// not the pid's: the host reads every file in the directory, and two services
// of one test process share a pid.
func writeExtraRecord(t *testing.T, dir, name, endpoint string) {
	t.Helper()
	rec := Record{
		PID: int64(os.Getpid()), StartedAt: ProcessStart(os.Getpid()),
		Endpoint: endpoint, Version: "test", Surface: "tui",
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, name+".json")) })
}

// twoServices starts two real browser services whose records both live under
// hostHome.
func twoServices(t *testing.T) (hostHome string, a, b *Service) {
	t.Helper()
	hostHome = shortTempDir(t)
	var err error
	a, err = Start(context.Background(), Options{Home: hostHome, Surface: "tui", Version: "A"})
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	homeB := shortTempDir(t)
	b, err = Start(context.Background(), Options{Home: homeB, Surface: "gateway", Version: "B"})
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	writeExtraRecord(t, RecordsDir(hostHome), "second", b.Status().Endpoint)
	return hostHome, a, b
}

func TestHostRelaysHelloToEveryHarness(t *testing.T) {
	fastHostScan(t)
	home, a, b := twoServices(t)
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)

	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{
		Version: "0.1.0", Chrome: "Mozilla/5.0", Profile: "default", ID: "ext-1",
	}})
	waitFor(t, "both harnesses to see the extension", func() bool {
		return len(a.Status().Connections) == 1 && len(b.Status().Connections) == 1
	})
	if got := a.Status().Connections[0].Profile; got != "default" {
		t.Fatalf("harness A profile = %q, want default", got)
	}
	if got := b.Status().Connections[0].ID; got != "ext-1" {
		t.Fatalf("harness B extension id = %q, want ext-1", got)
	}
}

func TestHostRoutesResponseToOrigin(t *testing.T) {
	fastHostScan(t)
	home, a, b := twoServices(t)
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)
	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}})
	waitFor(t, "both harnesses to connect", func() bool {
		return len(a.Status().Connections) == 1 && len(b.Status().Connections) == 1
	})

	type result struct {
		res json.RawMessage
		err error
	}
	resA := make(chan result, 1)
	go func() {
		res, err := a.Call(context.Background(), Request{Tool: "snapshot", TimeoutMs: 5000})
		resA <- result{res, err}
	}()
	resB := make(chan result, 1)
	go func() {
		res, err := b.Call(context.Background(), Request{Tool: "tabs", TimeoutMs: 400})
		resB <- result{res, err}
	}()

	var reqA Request
	deadline := time.Now().Add(3 * time.Second)
	for reqA.ID == "" {
		if time.Now().After(deadline) {
			t.Fatal("harness A's request never reached Chrome")
		}
		msg := chrome.read(t, time.Second)
		if msg == nil {
			continue
		}
		if FrameType(msg) != "request" {
			continue
		}
		req, err := FrameInto[Request](msg)
		if err != nil {
			t.Fatalf("FrameInto request: %v", err)
		}
		if req.Tool == "snapshot" {
			reqA = req
		}
	}
	// Answer A's request only: A's call returns, B's times out.
	chrome.send(t, Response{Type: "response", ID: reqA.ID, OK: true, Result: json.RawMessage(`{"text":"from A"}`)})
	select {
	case got := <-resA:
		if got.err != nil {
			t.Fatalf("harness A Call: %v", got.err)
		}
		if string(got.res) != `{"text":"from A"}` {
			t.Fatalf("harness A result = %s", got.res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("harness A's call did not return")
	}
	select {
	case got := <-resB:
		var browserErr *Error
		if !errors.As(got.err, &browserErr) || browserErr.Code != ErrTimeout {
			t.Fatalf("harness B Call = %+v, want TIMEOUT (its request was never answered)", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("harness B's call did not time out")
	}
}

func TestHostForwardsOneHelloAck(t *testing.T) {
	fastHostScan(t)
	home, a, b := twoServices(t)
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)
	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}})
	waitFor(t, "both harnesses to connect", func() bool {
		return len(a.Status().Connections) == 1 && len(b.Status().Connections) == 1
	})

	msg := chrome.read(t, 2*time.Second)
	if msg == nil || FrameType(msg) != "hello_ack" {
		t.Fatalf("first frame to Chrome = %v, want a hello_ack", msg)
	}
	ack, err := FrameInto[HelloAck](msg)
	if err != nil {
		t.Fatalf("FrameInto hello_ack: %v", err)
	}
	if ack.Harness.PID != os.Getpid() || (ack.Harness.Version != "A" && ack.Harness.Version != "B") {
		t.Fatalf("hello_ack harness = %+v", ack.Harness)
	}
	if extra := chrome.read(t, 250*time.Millisecond); extra != nil {
		t.Fatalf("Chrome received a second hello_ack: %v", extra)
	}
}

func TestHostRejectsOversizedRequest(t *testing.T) {
	fastHostScan(t)
	home, a, _ := twoServices(t)
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)
	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}})
	waitFor(t, "harness A to connect", func() bool { return len(a.Status().Connections) == 1 })
	// Chrome reads the hello_ack first: a native-messaging pipe is synchronous,
	// so an unread frame holds the host's harness reader.
	if msg := chrome.read(t, 2*time.Second); msg == nil || FrameType(msg) != "hello_ack" {
		t.Fatalf("first frame to Chrome = %v, want a hello_ack", msg)
	}

	big := `{"pad":"` + strings.Repeat("x", MaxChromeFrameBytes) + `"}`
	done := make(chan error, 1)
	go func() {
		_, err := a.Call(context.Background(), Request{Tool: "snapshot", Args: json.RawMessage(big), TimeoutMs: 5000})
		done <- err
	}()
	select {
	case err := <-done:
		var browserErr *Error
		if !errors.As(err, &browserErr) || browserErr.Code != ErrInternal {
			t.Fatalf("Call error = %v, want INTERNAL", err)
		}
		if !strings.Contains(browserErr.Message, "1 MiB") {
			t.Fatalf("message %q does not state the 1 MiB limit", browserErr.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the oversized request was neither forwarded nor refused")
	}
	if msg := chrome.read(t, 200*time.Millisecond); msg != nil {
		t.Fatalf("Chrome received an oversized request anyway: %.80s", msg)
	}
}

func TestHostExitClosesHarnessConnections(t *testing.T) {
	fastHostScan(t)
	home, a, b := twoServices(t)
	chrome := newFakeChrome(t)
	run := startHostRelay(t, home, chrome)
	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}})
	waitFor(t, "both harnesses to connect", func() bool {
		return len(a.Status().Connections) == 1 && len(b.Status().Connections) == 1
	})

	pending := make(chan error, 1)
	go func() {
		_, err := a.Call(context.Background(), Request{Tool: "snapshot", TimeoutMs: 10000})
		pending <- err
	}()
	for i := 0; i < 20; i++ {
		if msg := chrome.read(t, 100*time.Millisecond); msg != nil {
			break
		}
	}

	// Chrome closes the port: stdin EOF.
	_ = chrome.chromeIn.Close()
	select {
	case <-run.done:
		if run.err != nil {
			t.Fatalf("RunHost: %v", run.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunHost did not return after stdin closed")
	}
	waitFor(t, "both harnesses to drop their connections", func() bool {
		return len(a.Status().Connections) == 0 && len(b.Status().Connections) == 0
	})
	select {
	case err := <-pending:
		var browserErr *Error
		if !errors.As(err, &browserErr) || browserErr.Code != ErrNotConnected {
			t.Fatalf("pending call error = %v, want NOT_CONNECTED", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the pending call was not failed when the host exited")
	}
}

func TestHostPingsAnsweredWithPong(t *testing.T) {
	fastHostScan(t)
	home := shortTempDir(t)
	harness := newRawHarness(t, RecordsDir(home), "one")
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)

	harness.accept(t)
	hello := harness.read(t, 2*time.Second)
	if FrameType(hello) != "host" {
		t.Fatalf("first frame to a harness = %v, want the host hello", hello)
	}
	harness.send(t, Ping{Type: "ping"})
	pong := harness.read(t, 2*time.Second)
	if FrameType(pong) != "pong" {
		t.Fatalf("answer to ping = %v, want pong", pong)
	}
}

func TestHostReplaysCachedHelloToLateHarness(t *testing.T) {
	fastHostScan(t)
	home := shortTempDir(t)
	records := RecordsDir(home)
	chrome := newFakeChrome(t)
	startHostRelay(t, home, chrome)

	// Chrome announces the extension before any harness exists.
	chrome.send(t, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{
		Version: "0.1.0", Chrome: "Mozilla/5.0", Profile: "default", ID: "ext",
	}})
	time.Sleep(60 * time.Millisecond)

	first := newRawHarness(t, records, "first")
	first.accept(t)
	if msg := first.read(t, 2*time.Second); FrameType(msg) != "host" {
		t.Fatalf("first frame to harness A = %v, want the host hello", msg)
	}
	replayed := first.read(t, 2*time.Second)
	if FrameType(replayed) != "hello" {
		t.Fatalf("harness A did not receive the replayed hello: %v", replayed)
	}
	hello, err := FrameInto[Hello](replayed)
	if err != nil || hello.Extension.ID != "ext" {
		t.Fatalf("replayed hello = %+v, %v", hello, err)
	}
	first.send(t, HelloAck{Type: "hello_ack", Protocol: ProtocolVersion, Harness: HarnessInfo{Version: "A", PID: 1, Surface: "tui"}})
	if msg := chrome.read(t, 2*time.Second); msg == nil || FrameType(msg) != "hello_ack" {
		t.Fatalf("Chrome did not receive the first hello_ack: %v", msg)
	}

	// A second harness that starts later gets the same replay, and its
	// hello_ack is not forwarded again.
	second := newRawHarness(t, records, "second")
	second.accept(t)
	if msg := second.read(t, 2*time.Second); FrameType(msg) != "host" {
		t.Fatalf("first frame to harness B = %v, want the host hello", msg)
	}
	if msg := second.read(t, 2*time.Second); FrameType(msg) != "hello" {
		t.Fatalf("harness B did not receive the replayed hello: %v", msg)
	}
	second.send(t, HelloAck{Type: "hello_ack", Protocol: ProtocolVersion, Harness: HarnessInfo{Version: "B", PID: 1, Surface: "gateway"}})
	if extra := chrome.read(t, 250*time.Millisecond); extra != nil {
		t.Fatalf("Chrome received a second hello_ack: %v", extra)
	}
}

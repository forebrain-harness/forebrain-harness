package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func startTestService(t *testing.T) (*Service, string) {
	t.Helper()
	home := shortTempDir(t)
	svc, err := Start(context.Background(), Options{Home: home, Surface: "tui", Version: "test-version"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, home
}

// dialService connects a fake host relay to the service's endpoint.
func dialService(t *testing.T, svc *Service) net.Conn {
	t.Helper()
	conn, err := DialEndpoint(Record{Endpoint: svc.rec.Endpoint, Token: svc.rec.Token})
	if err != nil {
		t.Fatalf("DialEndpoint: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readFrame(t *testing.T, r *bufio.Reader) map[string]json.RawMessage {
	t.Helper()
	msg, err := Decode(r)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	return msg
}

// sendHello announces an extension on conn and reads the harness's hello_ack.
func sendHello(t *testing.T, conn net.Conn, br *bufio.Reader, profile string) {
	t.Helper()
	if err := Encode(conn, HostHello{Type: "host", Protocol: ProtocolVersion, Host: HostLinkName, Version: "test", PID: 1}); err != nil {
		t.Fatalf("encode host hello: %v", err)
	}
	if err := Encode(conn, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{
		Version: "0.1.0", Chrome: "Mozilla/5.0", Profile: profile, ID: "offdaengnilonmdlhojbjjcbnkgigaji",
	}}); err != nil {
		t.Fatalf("encode hello: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("no hello_ack from the harness")
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		msg, err := Decode(br)
		if err != nil {
			t.Fatalf("read after hello: %v", err)
		}
		if FrameType(msg) == "hello_ack" {
			_ = conn.SetReadDeadline(time.Time{})
			return
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestServiceAcceptsHostAndTracksExtension(t *testing.T) {
	svc, _ := startTestService(t)
	status := svc.Status()
	if !status.Listening || status.Endpoint == "" || status.PID != os.Getpid() {
		t.Fatalf("status before any connection = %+v", status)
	}
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	sendHello(t, conn, br, "default")

	waitFor(t, "the extension to be tracked", func() bool {
		return len(svc.Status().Connections) == 1
	})
	got := svc.Status().Connections[0]
	if got.Profile != "default" || got.Version != "0.1.0" || got.ID != "offdaengnilonmdlhojbjjcbnkgigaji" {
		t.Fatalf("tracked connection = %+v", got)
	}
}

func TestServiceRepliesHelloAck(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	if err := Encode(conn, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "work", ID: "ext"}}); err != nil {
		t.Fatalf("encode hello: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg := readFrame(t, bufio.NewReader(conn))
	if FrameType(msg) != "hello_ack" {
		t.Fatalf("first frame = %s, want hello_ack", FrameType(msg))
	}
	ack, err := FrameInto[HelloAck](msg)
	if err != nil {
		t.Fatalf("FrameInto hello_ack: %v", err)
	}
	if ack.Protocol != ProtocolVersion {
		t.Fatalf("hello_ack protocol = %d, want %d", ack.Protocol, ProtocolVersion)
	}
	if ack.Harness.PID != os.Getpid() || ack.Harness.Surface != "tui" || ack.Harness.Version != "test-version" {
		t.Fatalf("hello_ack harness = %+v", ack.Harness)
	}
}

func TestServiceCallRoundTrip(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	sendHello(t, conn, br, "default")

	type result struct {
		res json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := svc.Call(context.Background(), Request{
			Tool: "snapshot", Session: "s1", SessionTitle: "标题", Args: json.RawMessage(`{"tabId":3}`),
		})
		done <- result{res, err}
	}()

	msg := readFrame(t, br)
	if FrameType(msg) != "request" {
		t.Fatalf("harness sent %s, want a request", FrameType(msg))
	}
	req, err := FrameInto[Request](msg)
	if err != nil {
		t.Fatalf("FrameInto request: %v", err)
	}
	if req.Tool != "snapshot" || req.Session != "s1" || req.SessionTitle != "标题" || req.TimeoutMs != 15000 {
		t.Fatalf("request envelope = %+v", req)
	}
	if string(req.Args) != `{"tabId":3}` {
		t.Fatalf("request args = %s", req.Args)
	}
	if strings.TrimSpace(req.ID) == "" {
		t.Fatal("request carries no id")
	}
	if err := Encode(conn, Response{Type: "response", ID: req.ID, OK: true, Result: json.RawMessage(`{"text":"ready"}`)}); err != nil {
		t.Fatalf("encode response: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("Call: %v", got.err)
		}
		if string(got.res) != `{"text":"ready"}` {
			t.Fatalf("Call result = %s", got.res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Call did not return after the response")
	}
}

func TestServiceCallPassesExtensionErrorThrough(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	sendHello(t, conn, br, "default")

	errc := make(chan error, 1)
	go func() {
		_, err := svc.Call(context.Background(), Request{Tool: "click"})
		errc <- err
	}()
	req, err := FrameInto[Request](readFrame(t, br))
	if err != nil {
		t.Fatalf("FrameInto request: %v", err)
	}
	if err := Encode(conn, Response{Type: "response", ID: req.ID, OK: false, Error: &Error{
		Code: ErrStaleRef, Message: "ref e12 is stale", Hint: "snapshot again",
	}}); err != nil {
		t.Fatalf("encode response: %v", err)
	}
	got := <-errc
	var browserErr *Error
	if !errors.As(got, &browserErr) {
		t.Fatalf("Call error = %T %v, want *browser.Error", got, got)
	}
	if browserErr.Code != ErrStaleRef || browserErr.Message != "ref e12 is stale" || browserErr.Hint != "snapshot again" {
		t.Fatalf("error = %+v, want the extension's own code, message and hint", browserErr)
	}
}

func TestServiceCallTimeout(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	helloBody := Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}}
	if err := Encode(conn, helloBody); err != nil {
		t.Fatalf("encode hello: %v", err)
	}
	readFrame(t, br)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Call(context.Background(), Request{Tool: "wait_for", TimeoutMs: 80})
		done <- err
	}()
	req := readFrame(t, br)
	if FrameType(req) != "request" {
		t.Fatalf("expected a request frame, got %s", FrameType(req))
	}
	select {
	case err := <-done:
		var browserErr *Error
		if !errors.As(err, &browserErr) || browserErr.Code != ErrTimeout {
			t.Fatalf("Call error = %v, want TIMEOUT", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Call did not time out")
	}
}

func TestServiceCallFailsWhenConnCloses(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	if err := Encode(conn, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}}); err != nil {
		t.Fatalf("encode hello: %v", err)
	}
	readFrame(t, br)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Call(context.Background(), Request{Tool: "snapshot", TimeoutMs: 10000})
		done <- err
	}()
	if msg := readFrame(t, br); FrameType(msg) != "request" {
		t.Fatalf("expected a request frame, got %s", FrameType(msg))
	}
	_ = conn.Close()
	select {
	case err := <-done:
		var browserErr *Error
		if !errors.As(err, &browserErr) || browserErr.Code != ErrNotConnected {
			t.Fatalf("Call error = %v, want NOT_CONNECTED", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Call did not fail when the connection closed")
	}
}

func TestServiceByeFailsPendingAsNotConnected(t *testing.T) {
	svc, _ := startTestService(t)
	conn := dialService(t, svc)
	br := bufio.NewReader(conn)
	if err := Encode(conn, Hello{Type: "hello", Protocol: ProtocolVersion, Extension: ExtensionInfo{Profile: "default", ID: "ext"}}); err != nil {
		t.Fatalf("encode hello: %v", err)
	}
	readFrame(t, br)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Call(context.Background(), Request{Tool: "snapshot", TimeoutMs: 10000})
		done <- err
	}()
	readFrame(t, br)
	if err := Encode(conn, Ping{Type: "bye"}); err != nil {
		t.Fatalf("encode bye: %v", err)
	}
	select {
	case err := <-done:
		var browserErr *Error
		if !errors.As(err, &browserErr) || browserErr.Code != ErrNotConnected {
			t.Fatalf("Call error = %v, want NOT_CONNECTED after bye", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bye did not fail the pending call")
	}
	waitFor(t, "the connection to be dropped after bye", func() bool {
		return len(svc.Status().Connections) == 0
	})
}

func TestServiceMultipleProfilesNeedSelection(t *testing.T) {
	svc, _ := startTestService(t)
	connA := dialService(t, svc)
	brA := bufio.NewReader(connA)
	sendHello(t, connA, brA, "alpha")
	connB := dialService(t, svc)
	brB := bufio.NewReader(connB)
	sendHello(t, connB, brB, "beta")
	waitFor(t, "both connections", func() bool { return len(svc.Status().Connections) == 2 })

	_, err := svc.Call(context.Background(), Request{Tool: "snapshot", TimeoutMs: 200})
	var browserErr *Error
	if !errors.As(err, &browserErr) || browserErr.Code != ErrNotConnected {
		t.Fatalf("Call without a profile: err = %v, want NOT_CONNECTED", err)
	}
	if !strings.Contains(browserErr.Hint, "alpha") || !strings.Contains(browserErr.Hint, "beta") {
		t.Fatalf("hint %q does not list the connected profiles", browserErr.Hint)
	}
	if !strings.Contains(browserErr.Message, "forebrain browser install") {
		t.Fatalf("message %q is not the fixed not-connected sentence", browserErr.Message)
	}

	_, unknown := svc.Call(context.Background(), Request{Tool: "snapshot", Profile: "gamma", TimeoutMs: 200})
	browserErr = nil
	if !errors.As(unknown, &browserErr) || browserErr.Code != ErrNotConnected {
		t.Fatalf("Call with an unknown profile: err = %v, want NOT_CONNECTED", unknown)
	}
	if !strings.Contains(browserErr.Hint, `"gamma"`) {
		t.Fatalf("hint %q does not name the profile that was asked for", browserErr.Hint)
	}

	// The named profile's connection is the one that receives the request.
	done := make(chan error, 1)
	go func() {
		_, err := svc.Call(context.Background(), Request{Tool: "tabs", Profile: "beta", TimeoutMs: 300})
		done <- err
	}()
	msg := readFrame(t, brB)
	req, err := FrameInto[Request](msg)
	if err != nil || req.Tool != "tabs" {
		t.Fatalf("conn beta received %s (%v)", msg, err)
	}
	_ = Encode(connB, Response{Type: "response", ID: req.ID, OK: true, Result: json.RawMessage(`{"text":"ok"}`)})
	if err := <-done; err != nil {
		t.Fatalf("Call on profile beta: %v", err)
	}
	_ = connA.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if extra, err := Decode(brA); err == nil {
		t.Fatalf("conn alpha received another connection's request: %s", extra)
	}
}

func TestServiceCloseRemovesRecordAndSocket(t *testing.T) {
	svc, home := startTestService(t)
	recordPath := filepath.Join(RecordsDir(home), fmt.Sprintf("%d.json", os.Getpid()))
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("record missing while running: %v", err)
	}
	records, err := ReadRecords(RecordsDir(home))
	if err != nil || len(records) != 1 || records[0].Surface != "tui" {
		t.Fatalf("ReadRecords while running = %+v, %v", records, err)
	}
	endpoint := svc.Status().Endpoint
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Fatalf("record still exists after Close: %v", err)
	}
	if _, err := os.Stat(endpoint); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after Close: %v", err)
	}
	if status := svc.Status(); status.Listening {
		t.Fatalf("Status after Close = %+v, want not listening", status)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := svc.Call(context.Background(), Request{Tool: "snapshot"}); err == nil {
		t.Fatal("a closed service answered a call")
	}
}

func TestServiceCleansStaleRecordsOnStart(t *testing.T) {
	home := shortTempDir(t)
	dir := RecordsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dead := int64(1 << 22)
	if ProcessStart(int(dead)) != 0 {
		t.Skipf("pid %d unexpectedly alive on this machine", dead)
	}
	deadRecord, err := WriteRecord(dir, Record{PID: dead, Endpoint: "/nonexistent/x.sock"})
	if err != nil {
		t.Fatalf("WriteRecord: %v", err)
	}
	deadSocket := filepath.Join(dir, fmt.Sprintf("%d.sock", dead))
	if err := os.WriteFile(deadSocket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := Start(context.Background(), Options{Home: home, Surface: "gateway", Version: "v"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.Close()
	if _, err := os.Stat(deadRecord); !os.IsNotExist(err) {
		t.Fatalf("stale record survived Start: %v", err)
	}
	if _, err := os.Stat(deadSocket); !os.IsNotExist(err) {
		t.Fatalf("stale socket survived Start: %v", err)
	}
	live, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(live) != 1 || live[0].PID != int64(os.Getpid()) || live[0].Surface != "gateway" {
		t.Fatalf("records after Start = %+v, want only this process's", live)
	}
}

// TestLiveExtension drives a real Chrome with the Forebrain Browser extension
// loaded: the whole loop a conversation takes — open a tab, snapshot it, type
// into a field, click a link, read the page, screenshot it, close the group.
//
// It is skipped unless FOREBRAIN_BROWSER_LIVE is set, because it needs the
// extension loaded in a running Chrome. It also uses the real forebrain home:
// the native-messaging host Chrome starts resolves the home from the marker
// `forebrain browser install` wrote, never from this process's environment, so
// a temporary home could never reach it. The test writes nothing outside its
// own socket and record under that home, and Close removes them.
func TestLiveExtension(t *testing.T) {
	if strings.TrimSpace(os.Getenv("FOREBRAIN_BROWSER_LIVE")) == "" {
		t.Skip("set FOREBRAIN_BROWSER_LIVE=1 with the extension loaded in a running Chrome to run the live round trip")
	}
	home := liveHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/next" {
			_, _ = w.Write([]byte(`<!doctype html><title>Forebrain live next</title><h1>Next</h1><p>The next page.</p>`))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><title>Forebrain live</title><h1>Forebrain live</h1>
<a id="next" href="/next">Next page</a>
<input id="name" placeholder="Your name">
<button id="go">Go</button>`))
	}))
	defer srv.Close()

	svc, err := Start(context.Background(), Options{Home: home, Surface: "test", Version: "test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = svc.Close() }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && len(svc.Status().Connections) == 0 {
		time.Sleep(100 * time.Millisecond)
	}
	if len(svc.Status().Connections) == 0 {
		t.Fatalf("the extension did not connect to this process within 10s.\n"+
			"Check: the toolbar popup says 已连接 (connected), `forebrain browser status` shows the install, "+
			"and chrome://extensions → Forebrain Browser → service worker has no console error.\nEndpoint: %s",
			svc.Status().Endpoint)
	}

	session := fmt.Sprintf("live-test-%d", time.Now().UnixNano())
	type liveResult struct {
		Text  string `json:"text"`
		Image *struct {
			Mime string `json:"mime"`
			Data string `json:"data"`
		} `json:"image"`
	}
	call := func(tool string, args map[string]any, timeoutMs int) liveResult {
		t.Helper()
		var rawArgs json.RawMessage
		if args != nil {
			data, err := json.Marshal(args)
			if err != nil {
				t.Fatalf("marshal args for %s: %v", tool, err)
			}
			rawArgs = data
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs+5000)*time.Millisecond)
		defer cancel()
		raw, err := svc.Call(ctx, Request{Type: "request", Session: session, SessionTitle: "live", Tool: tool, Args: rawArgs, TimeoutMs: timeoutMs})
		if err != nil {
			t.Fatalf("%s failed: %v", tool, err)
		}
		var out liveResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s answered something else than the expected JSON: %v (%s)", tool, err, string(raw))
		}
		return out
	}

	// status: the link is up.
	status := call("status", nil, 15000)
	if !strings.Contains(status.Text, "connected") {
		t.Fatalf("status = %q, want a connected host link", status.Text)
	}

	// tab_open: a tab of this conversation's own group on the test page.
	opened := call("tab_open", map[string]any{"url": srv.URL, "title": "live"}, 45000)
	if !strings.Contains(opened.Text, "Opened tab") {
		t.Fatalf("tab_open = %q", opened.Text)
	}

	// snapshot: the page's elements, with refs to address them by.
	snap := call("snapshot", map[string]any{"maxChars": 25000}, 15000)
	if !strings.Contains(snap.Text, "[e") || !strings.Contains(snap.Text, `link "Next page"`) {
		t.Fatalf("snapshot = %q, want refs and the Next page link", snap.Text)
	}
	inputRef := liveRef(t, snap.Text, `textbox "Your name"`)
	nextRef := liveRef(t, snap.Text, `link "Next page"`)

	// type: the value is read back off the field.
	typed := call("type", map[string]any{"ref": inputRef, "text": "forebrain"}, 15000)
	if !strings.Contains(typed.Text, `value="forebrain"`) {
		t.Fatalf("type = %q, want the value read back", typed.Text)
	}

	// click: following the link navigates the tab.
	clicked := call("click", map[string]any{"ref": nextRef}, 20000)
	if !strings.Contains(clicked.Text, "Navigated →") || !strings.Contains(clicked.Text, "/next") {
		t.Fatalf("click = %q, want a navigation to /next", clicked.Text)
	}

	// read_text: the page after the click.
	read := call("read_text", nil, 15000)
	if !strings.Contains(read.Text, "Next") {
		t.Fatalf("read_text = %q, want the next page's text", read.Text)
	}

	// screenshot: the pixels come back as a JPEG.
	shot := call("screenshot", map[string]any{"maxWidth": 800}, 20000)
	if shot.Image == nil || shot.Image.Mime != "image/jpeg" || len(shot.Image.Data) < 100 {
		t.Fatalf("screenshot = %q (image %+v), want a JPEG", shot.Text, shot.Image)
	}

	// done: the group is closed again.
	done := call("done", map[string]any{"keep": false}, 15000)
	if !strings.Contains(done.Text, "Closed") {
		t.Fatalf("done = %q, want the group closed", done.Text)
	}
	tabs := call("tabs", nil, 15000)
	if strings.Contains(tabs.Text, srv.URL) {
		t.Fatalf("the test tab is still open after done: %q", tabs.Text)
	}
}

// liveHome is the real forebrain home the installer wrote: FOREBRAIN_HOME when
// the caller set it, else ~/.forebrain.
func liveHome(t *testing.T) string {
	t.Helper()
	if value := strings.TrimSpace(os.Getenv("FOREBRAIN_HOME")); value != "" {
		return value
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home directory: %v", err)
	}
	return filepath.Join(dir, ".forebrain")
}

// liveRef reads the ref a snapshot line was given: the line that carries
// marker reads "[e12] …marker…".
func liveRef(t *testing.T, snapshot, marker string) string {
	t.Helper()
	pattern := regexp.MustCompile(`\[(e[0-9]+)\] [^\n]*` + regexp.QuoteMeta(marker))
	match := pattern.FindStringSubmatch(snapshot)
	if len(match) != 2 {
		t.Fatalf("no snapshot line for %s in:\n%s", marker, snapshot)
	}
	return match[1]
}

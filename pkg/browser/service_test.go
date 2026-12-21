package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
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

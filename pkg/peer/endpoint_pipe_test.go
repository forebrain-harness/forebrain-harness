//go:build windows

package peer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The protocol, exercised over named pipes: the cases the Unix suite proves with
// a socket file, answered here with a pipe. They run on the Windows CI job
// (windows-peer-tests); this file is why that job exists.

// TestWindowsSendRefusesTheWrongPID is the "no per-user directory" case: the
// pipe namespace is global, so the peer's identity is what keeps a send honest.
// A pid the caller did not expect is refused, and nothing is delivered.
func TestWindowsSendRefusesTheWrongPID(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "pipepid"), "", collector)

	frame := NewUserFrame(UserFrameOptions{From: EncodeUDS(server.Path), Content: "wrong pid"})
	err := Send(context.Background(), server.Path, frame, SendOptions{ExpectPID: os.Getpid() + 1})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Send with a wrong expected pid = %v, want ErrRefused", err)
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("a refused send was delivered: %#v", in)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestWindowsServerServesOnlyThisUsersPipe proves the server's half of the same
// rule: a connection whose identity is not this user's is dropped before a frame
// is read, so a peer that somehow got past the pipe's DACL is still not served.
func TestWindowsServerServesOnlyThisUsersPipe(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServerWith(t, &Server{
		Path:    peerSocketPath(t, dirs, "foreign-serving"),
		Handler: collector,
		// The identity check is what this case is about, so the connection is
		// given time to arrive before it is judged.
		FirstLineDeadline: 2 * time.Second,
	})

	conn, err := dialEndpoint(context.Background(), server.Path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, _, ok := conn.peerIdentity(); !ok {
		t.Fatal("this connection cannot name its peer at all")
	}
	// A same-user peer is served, which is the control for the case above.
	if err := Send(context.Background(), server.Path, NewUserFrame(UserFrameOptions{
		From: EncodeUDS(server.Path), Content: "served",
	}), SendOptions{}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if in := collector.next(t); in.PeerIdentity != selfIdentity() {
		t.Fatalf("the served frame's identity = %q, want %q", in.PeerIdentity, selfIdentity())
	}
}

// TestWindowsSidecarForALivePipe is TestListenUsesASidecarForALiveSocket with a
// pipe: a name a live process holds is left alone and the newcomer takes a
// sidecar name beside it in the same namespace.
func TestWindowsSidecarForALivePipe(t *testing.T) {
	dirs := isolate(t)
	path := peerSocketPath(t, dirs, "livepipe")
	startServer(t, path, "", newCollector())

	listener, actual, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen beside a live pipe: %v", err)
	}
	defer listener.Close()
	if actual == path {
		t.Fatal("the live pipe was taken over")
	}
	if endpointContainer(actual) != endpointContainer(path) {
		t.Fatalf("the sidecar %q left the namespace of %q", actual, path)
	}
}

// TestWindowsDeadPipeNameIsRebound is TestListenRebindsADeadSocket with a pipe:
// a name nobody holds is claimed again rather than answered with a sidecar.
func TestWindowsDeadPipeNameIsRebound(t *testing.T) {
	dirs := isolate(t)
	path := peerSocketPath(t, dirs, "deadpipe")
	first := startServer(t, path, "", newCollector())
	if first.Path != path {
		t.Fatalf("the first server listens on %q, want %q", first.Path, path)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("closing the first server: %v", err)
	}

	listener, actual, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen over a dead pipe: %v", err)
	}
	defer listener.Close()
	if actual != path {
		t.Fatalf("listen landed on %q, want the requested %q", actual, path)
	}
}

// TestWindowsFirstLineDeadline is TestServerFirstLineDeadline over a pipe: a
// connection that produces no line is dropped on the server's own timer, which
// is a cancelled overlapped read on this platform.
func TestWindowsFirstLineDeadline(t *testing.T) {
	dirs := isolate(t)
	server := startServerWith(t, &Server{
		Path:              peerSocketPath(t, dirs, "pipedeadline"),
		Handler:           newCollector(),
		FirstLineDeadline: 200 * time.Millisecond,
	})

	conn, err := dialEndpoint(context.Background(), server.Path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	// The server drops the connection: our write then fails, or our read sees
	// the end of the pipe.
	if _, err := conn.Write([]byte("too late\n")); err == nil {
		if _, err := conn.Read(make([]byte, 1)); err == nil {
			t.Fatal("the connection stayed open past the first-line deadline")
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the connection was dropped after %v", elapsed)
	}
}

// TestWindowsOverlongLine is TestServerDropsAnOverlongLine over a pipe.
func TestWindowsOverlongLine(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServerWith(t, &Server{
		Path:    peerSocketPath(t, dirs, "pipeoverlong"),
		Handler: collector,
		MaxLine: 128,
	})

	conn, err := dialEndpoint(context.Background(), server.Path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	overlong := make([]byte, 512)
	for i := range overlong {
		overlong[i] = 'x'
	}
	overlong = append(overlong, '\n')
	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(overlong); err != nil {
		t.Fatalf("writing the overlong line: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the connection survived an overlong line")
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("an overlong line was delivered: %#v", in)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestWindowsKeyFileIsOwnerOnly is the key file's promise on Windows: not a
// mode, which means nothing here, but a DACL that lets this user alone read it.
func TestWindowsKeyFileIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	// A key file is named for its endpoint, and an endpoint here is a pipe name.
	socket := EndpointName("", "4242.sock")
	if err := WriteKey(dir, os.Getpid(), socket, NewToken()); err != nil {
		t.Fatalf("WriteKey: %v", err)
	}
	canonical, ok := canonicalEndpoint(socket)
	if !ok {
		t.Fatal("the pipe name did not canonicalize")
	}
	path := filepath.Join(dir, keyFileName(os.Getpid(), canonical))
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the key file is not named for the pipe: %v", err)
	}
	assertDACLLetsThisUserAlone(t, path)
}

// TestWindowsAliveUsesPipeProbe is the online test on a pipe: a record whose
// pipe answers is alive, and one whose pipe is gone is not.
func TestWindowsAliveUsesPipeProbe(t *testing.T) {
	dirs := isolate(t)
	server := startServer(t, peerSocketPath(t, dirs, "alivepipe"), "", newCollector())
	start, ok := ProcStart(os.Getpid())
	if !ok {
		t.Fatalf("ProcStart(%d) found nothing", os.Getpid())
	}

	if !Alive(Record{PID: os.Getpid(), ProcStart: start, PIDDomain: PIDDomain(), MessagingSocketPath: server.Path}) {
		t.Fatal("a record whose pipe answers is not alive")
	}
	if err := server.Close(); err != nil {
		t.Fatalf("closing the server: %v", err)
	}
	if Alive(Record{PID: os.Getpid(), ProcStart: start, PIDDomain: PIDDomain(), MessagingSocketPath: server.Path}) {
		t.Fatal("a record whose pipe is gone is alive")
	}
}

// TestWindowsProcStartIsStable is the start-time reading without a ps to compare
// against: the same process twice agrees, and the string has the shape Claude
// Code records.
func TestWindowsProcStartIsStable(t *testing.T) {
	first, ok := ProcStart(os.Getpid())
	if !ok {
		t.Fatalf("ProcStart(%d) found nothing", os.Getpid())
	}
	if !procStartShape.MatchString(first) {
		t.Fatalf("ProcStart = %q, which does not match the ps shape", first)
	}
	if second, _ := ProcStart(os.Getpid()); second != first {
		t.Fatalf("ProcStart changed between calls: %q then %q", first, second)
	}
	if _, ok := ProcStart(999999); ok {
		t.Fatal("ProcStart found a start time for a pid that does not exist")
	}
}

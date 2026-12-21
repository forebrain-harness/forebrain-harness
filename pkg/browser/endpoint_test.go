package browser

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// shortTempDir is a temporary directory with a path short enough for a unix
// socket (t.TempDir's /var/folders/... path can exceed the 103-byte limit).
func shortTempDir(t *testing.T) string {
	t.Helper()
	base := "/private/tmp"
	if runtime.GOOS != "darwin" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "fbb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestEndpointUnixPeerUID(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix peer credentials are not a Windows transport")
	}
	dir := shortTempDir(t)
	listener, err := Listen(dir, os.Getpid(), "")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer listener.Close()

	// This process dialing itself passes the peer-uid check, and the accepted
	// connection is the one that was dialed.
	dialed, err := net.Dial("unix", listener.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer dialed.Close()
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer accepted.Close()

	local, ok := accepted.(*net.UnixConn)
	if !ok {
		// The Windows listener returns a wrapped connection; this test skips there.
		t.Fatalf("accepted connection is %T, want *net.UnixConn", accepted)
	}
	if !checkPeerUID(local, os.Getuid()) {
		t.Fatal("checkPeerUID rejected this process's own uid")
	}
	if checkPeerUID(local, os.Getuid()+1) {
		t.Fatal("checkPeerUID accepted a foreign uid")
	}
}

func TestEndpointSocketMode0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses a loopback port, not a socket file")
	}
	dir := shortTempDir(t)
	listener, err := Listen(dir, os.Getpid(), "")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer listener.Close()
	info, err := os.Stat(listener.Addr())
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("socket mode = %o, want 600", mode)
	}
	if filepath.Base(listener.Addr()) != strconv.Itoa(os.Getpid())+".sock" {
		t.Fatalf("socket name = %s, want <pid>.sock", filepath.Base(listener.Addr()))
	}
}

func TestEndpointCloseRemovesSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses a loopback port, not a socket file")
	}
	dir := shortTempDir(t)
	listener, err := Listen(dir, os.Getpid(), "")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	path := listener.Addr()
	if err := listener.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("socket file still exists after Close: %v", err)
	}
}

func TestEndpointRefusesPathOverUnixLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses a loopback port, not a socket file")
	}
	dir := filepath.Join(shortTempDir(t), "deep")
	long := filepath.Join(dir, "0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789")
	if len(long)+len("/999999.sock") <= maxSocketPath {
		t.Fatalf("test path %d bytes is not over the %d-byte limit", len(long), maxSocketPath)
	}
	if _, err := Listen(long, os.Getpid(), ""); err == nil {
		t.Fatal("Listen accepted a path over the unix socket limit")
	}
}

func TestEndpointWindowsAuth(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the token handshake is the Windows transport's admission step")
	}
	dir := shortTempDir(t)
	listener, err := Listen(dir, os.Getpid(), "secret-token")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer listener.Close()

	rec := Record{Endpoint: listener.Addr(), Token: "secret-token"}
	good, err := DialEndpoint(rec)
	if err != nil {
		t.Fatalf("DialEndpoint: %v", err)
	}
	defer good.Close()
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer accepted.Close()
	if got, err := Decode(bufio.NewReader(accepted)); err != nil || FrameType(got) != "auth" {
		t.Fatalf("accepted connection did not carry the auth frame: %v %v", got, err)
	}

	// A wrong token is refused: Accept keeps waiting until the listener closes.
	bad, err := net.Dial("tcp", listener.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer bad.Close()
	if err := Encode(bad, map[string]any{"type": "auth", "token": "wrong"}); err != nil {
		t.Fatalf("encode auth: %v", err)
	}
	_ = listener.Close()
	if _, err := listener.Accept(); err == nil {
		t.Fatal("Accept returned a connection with the wrong token")
	}
}

package peer

import (
	"io"
	"regexp"
	"time"
)

// endpointConn is one connection to a peer over this machine's local
// transport: a Unix socket on darwin and linux, a named pipe on Windows. The
// server and the client are written against this, never against a platform
// type, so all three platforms run the same protocol code.
type endpointConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	// CloseWrite ends this side's output: the peer reads EOF and the
	// connection stays open until it closes its own side.
	CloseWrite() error
	// peerIdentity is who the kernel says is on the other end: its pid and
	// this machine's user identity for it ("<uid>" on darwin/linux, the user
	// SID on Windows).
	//
	// darwin and linux ask the socket (LOCAL_PEERCRED, SO_PEERCRED). Windows
	// has no single call for both ends: a pipe server impersonates its client
	// (ImpersonateNamedPipeClient, then the thread's token), while a pipe
	// client cannot impersonate the server at all and instead reads the pid
	// GetNamedPipeServerProcessId gives it and opens that process's own token.
	// Both routes are proven by endpoint_windows_test.go, and both ends of a
	// connection get the same answer they would get on a Unix socket.
	peerIdentity() (pid int, identity string, ok bool)
}

// endpointListener accepts endpointConns until it is closed.
type endpointListener interface {
	Accept() (endpointConn, error)
	Close() error
}

// Every platform file — endpoint_unix.go, endpoint_windows.go and
// endpoint_other.go — provides the same functions:
//
//	listenEndpoint(name string) (endpointListener, error)
//	dialEndpoint(ctx context.Context, name string) (endpointConn, error)
//	endpointAlive(name string) bool
//	endpointIsSymlink(name string) bool
//	endpointInUse(err error) bool
//	endpointGone(err error) bool
//	endpointBusy(err error) bool
//	removeEndpoint(name string) error
//	canonicalEndpoint(name string) (string, bool)
//	sidecarEndpoint(name string) (string, bool)
//	deadSidecars(name string) []string
//	endpointNamespace() string
//	endpointHasDirectory() bool
//	restrictToOwner(path string) error
//	EndpointName(namespace, base string) string
//
// endpointHasDirectory is the one fact the protocol code branches on: on
// darwin and linux an endpoint is a file in a directory that must be vetted
// before listening, on Windows it is a name in a global pipe namespace and the
// pipe's own DACL plus the identity check stand in for the directory.

// sidecarPattern is the shape of a sidecar name for the endpoint in question:
// <name>-<8 hex digits>.sock.
var sidecarPattern = regexp.MustCompile(`^(.+)-[0-9a-f]{8}\.sock$`)

// SelfIdentity is this process's user identity as the protocol names it: the
// decimal uid on darwin and linux, the user SID on Windows. It is the identity
// every peer this process talks to must also carry.
func SelfIdentity() string { return selfIdentity() }

// RemoveEndpoint removes the endpoint called name. A socket file is unlinked;
// a named pipe leaves nothing behind once its handle is closed, so there the
// call succeeds without doing anything.
func RemoveEndpoint(name string) error { return removeEndpoint(name) }

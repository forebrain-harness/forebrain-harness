//go:build darwin || linux

package peer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// unixConn is one Unix socket connection seen through endpointConn.
type unixConn struct{ *net.UnixConn }

// peerIdentity asks the kernel who is on the other end, and names the user the
// way the protocol does everywhere: the decimal uid.
func (c unixConn) peerIdentity() (int, string, bool) {
	pid, uid, ok := peerCreds(c.UnixConn)
	if !ok {
		return 0, "", false
	}
	return pid, strconv.Itoa(uid), true
}

// unixListener is a listening Unix socket seen through endpointListener.
type unixListener struct{ *net.UnixListener }

// Accept hands over connections until the listener closes. A connection that
// is not a local socket is closed and skipped, exactly as the accept loop used
// to skip it.
func (l unixListener) Accept() (endpointConn, error) {
	for {
		conn, err := l.UnixListener.Accept()
		if err != nil {
			return nil, err
		}
		if socket, ok := conn.(*net.UnixConn); ok {
			return unixConn{socket}, nil
		}
		conn.Close()
	}
}

// listenEndpoint listens on the socket at name and restricts it to this user.
func listenEndpoint(name string) (endpointListener, error) {
	listener, err := net.Listen("unix", name)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(name, socketFileMode); err != nil {
		listener.Close()
		return nil, err
	}
	socket, ok := listener.(*net.UnixListener)
	if !ok {
		listener.Close()
		return nil, fmt.Errorf("peer: %s is not a local socket", name)
	}
	return unixListener{socket}, nil
}

// dialEndpoint connects to the socket at name.
func dialEndpoint(ctx context.Context, name string) (endpointConn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", name)
	if err != nil {
		return nil, err
	}
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("peer: %s is not a local socket", name)
	}
	return unixConn{socket}, nil
}

// endpointAlive dials the endpoint with the short probe timeout. A busy
// socket answers the same question as an accepted connection: someone is
// listening.
func endpointAlive(name string) bool {
	conn, err := net.DialTimeout("unix", name, aliveDialTimeout)
	if err == nil {
		conn.Close()
		return true
	}
	return endpointBusy(err)
}

// endpointIsSymlink reports whether name is a symbolic link rather than an
// endpoint this user's process created.
func endpointIsSymlink(name string) bool {
	info, err := os.Lstat(name)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

// endpointInUse reports that the name is already held.
func endpointInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// endpointGone reports that nothing is, or ever was, listening on the name.
func endpointGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.ECONNREFUSED)
}

// endpointBusy reports an endpoint someone holds but cannot serve right now.
func endpointBusy(err error) bool { return errors.Is(err, syscall.EBUSY) }

// removeEndpoint unlinks the socket file.
func removeEndpoint(name string) error { return os.Remove(name) }

// canonicalEndpoint is the absolute, cleaned form of a socket path — the same
// path whichever process names it, which is what makes the key file findable.
func canonicalEndpoint(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	absolute, err := filepath.Abs(name)
	if err != nil {
		return "", false
	}
	return filepath.Clean(absolute), true
}

// sidecarEndpoint is an unused-looking alternate name beside name.
func sidecarEndpoint(name string) (string, bool) {
	base := strings.TrimSuffix(filepath.Base(name), ".sock")
	suffix, err := randomHex(4)
	if err != nil {
		return "", false
	}
	return filepath.Join(filepath.Dir(name), base+"-"+suffix+".sock"), true
}

// deadSidecars are the sidecar sockets beside name whose process is gone, so a
// long-lived directory does not fill with dead names.
func deadSidecars(name string) []string {
	dir := filepath.Dir(name)
	base := strings.TrimSuffix(filepath.Base(name), ".sock")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dead []string
	for _, entry := range entries {
		match := sidecarPattern.FindStringSubmatch(entry.Name())
		if match == nil || match[1] != base {
			continue
		}
		candidate := filepath.Join(dir, entry.Name())
		if endpointAlive(candidate) {
			continue
		}
		dead = append(dead, candidate)
	}
	return dead
}

// endpointNamespace is empty: on darwin and linux an endpoint is a file in a
// directory, and the directory is the namespace.
func endpointNamespace() string { return "" }

// EndpointHasDirectory is true: the directory an endpoint lives in is vetted
// before listening.
//
// A caller outside this package asks through this name, so a test in another
// package can tell where an endpoint lives before it arranges for one to
// fail.
func EndpointHasDirectory() bool { return true }

// endpointHasDirectory is this package's own spelling of the same question.
func endpointHasDirectory() bool { return EndpointHasDirectory() }

// restrictToOwner does nothing: the mode a key file is written with already
// lets this user alone read it.
func restrictToOwner(string) error { return nil }

// EndpointName is the socket called base in the directory namespace.
func EndpointName(namespace, base string) string { return filepath.Join(namespace, base) }

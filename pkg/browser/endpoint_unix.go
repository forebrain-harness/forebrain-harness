//go:build darwin || linux

package browser

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

// socketFileMode is the mode the socket is created with: owner-only, so the
// peer-uid check below is the second line rather than the only one.
const socketFileMode = 0o600

// unixListener is a listening Unix socket that admits only this user's
// processes.
type unixListener struct {
	*net.UnixListener
	path string
}

// Accept hands over connections until the listener closes. A connection that
// does not come from this user is closed and skipped.
func (l *unixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.UnixListener.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if !checkPeerUID(conn, os.Getuid()) {
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

// Addr is the socket path, which is what a registration record carries.
func (l *unixListener) Addr() string { return l.path }

// Close stops listening and removes the socket file.
func (l *unixListener) Close() error {
	err := l.UnixListener.Close()
	if removeErr := os.Remove(l.path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil {
		err = removeErr
	}
	return err
}

// checkPeerUID reports whether the process on the other end runs as want. A
// socket whose peer cannot be named is refused: an unidentifiable connection
// is not this user's.
func checkPeerUID(conn *net.UnixConn, want int) bool {
	uid, ok := peerUID(conn)
	return ok && uid == want
}

// listen creates this process's socket in dir.
func listen(dir string, pid int, token string) (Listener, error) {
	if pid <= 0 {
		return nil, errors.New("browser: endpoint needs a positive pid")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, strconv.Itoa(pid)+".sock")
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("browser: socket path %s is %d bytes, over the %d-byte unix limit: set FOREBRAIN_HOME to a shorter directory", path, len(path), maxSocketPath)
	}
	// A previous crash may have left the name behind; a live listener never
	// shares a pid, so removing it is always right.
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, socketFileMode); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, err
	}
	socket, ok := listener.(*net.UnixListener)
	if !ok {
		_ = listener.Close()
		return nil, fmt.Errorf("browser: %s is not a local socket", path)
	}
	return &unixListener{UnixListener: socket, path: path}, nil
}

// dialEndpoint connects to the socket a record names. There is no admission
// step on this side: the socket's mode and the listener's peer check are the
// admission.
func dialEndpoint(rec Record) (net.Conn, error) {
	conn, err := net.DialTimeout("unix", rec.Endpoint, dialTimeout)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

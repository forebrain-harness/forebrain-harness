package peer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

// The three ways a send fails, so a caller can tell "that peer is gone, forget
// it" from "try again later" from "this will never work".
var (
	// ErrPeerGone is a target that does not exist any more.
	ErrPeerGone = errors.New("peer: the peer is gone")
	// ErrTransient is a target that is busy or too slow right now.
	ErrTransient = errors.New("peer: the peer is temporarily unavailable")
	// ErrRefused is a send this package will not make as asked.
	ErrRefused = errors.New("peer: the peer refused the message")
)

// sendTimeout is the whole budget of one send: dialling and writing.
const sendTimeout = 5 * time.Second

// SendOptions are the checks one send needs beyond its target.
type SendOptions struct {
	// NoFollowSymlink refuses a target that is a symbolic link: receipts and
	// idle notices may only go to a socket this user's process created.
	NoFollowSymlink bool
	// ExpectPID, when set, requires the peer at the other end to be that pid
	// of this user.
	ExpectPID int
	// KeyDir is the rendezvous directory to look the peer's token up in. An
	// empty KeyDir sends unauthenticated, which POSIX peers accept.
	KeyDir string
	// Timeout replaces the protocol's 5s send budget.
	Timeout time.Duration
}

// peerIdentityFunc is how this side learns who the kernel says is on the other
// end of a connection: a send asks before it writes, and the server asks before
// it reads.
type peerIdentityFunc func(conn endpointConn) (pid int, identity string, ok bool)

// peerIdentityOf holds the one in force. It is replaced only by a test that has
// to stand another identity in the kernel's place, and read atomically because a
// server's connection goroutines read it while a test swaps it.
var peerIdentityOf atomic.Pointer[peerIdentityFunc]

// connPeerIdentity is the real answer: the platform's own.
func connPeerIdentity(conn endpointConn) (int, string, bool) { return conn.peerIdentity() }

// peerIdentity is the identity in force for conn.
func peerIdentity(conn endpointConn) (int, string, bool) {
	if f := peerIdentityOf.Load(); f != nil {
		return (*f)(conn)
	}
	return connPeerIdentity(conn)
}

// setPeerIdentity installs f as the identity in force, and returns the call that
// puts back what was there.
func setPeerIdentity(f peerIdentityFunc) (restore func()) {
	previous := peerIdentityOf.Swap(&f)
	return func() {
		if previous == nil {
			peerIdentityOf.Store(nil)
			return
		}
		peerIdentityOf.Store(previous)
	}
}

// verifyPeerIdentity is the one rule every send applies to the peer the
// kernel names: it must be this user's process, and the pid the caller
// expected when it named one. Windows has no per-user socket directory to
// stand in for the first half — the pipe namespace is global — so it is
// checked on every platform, every send.
func verifyPeerIdentity(pid int, identity string, expectPID int) error {
	if identity != selfIdentity() {
		return fmt.Errorf("%w: the peer is not this user's process", ErrRefused)
	}
	if expectPID > 0 && pid != expectPID {
		return fmt.Errorf("%w: expected pid %d of this user, found pid %d", ErrRefused, expectPID, pid)
	}
	return nil
}

// Send writes one frame to a peer's endpoint, authenticating first when the
// peer's key file is in KeyDir.
func Send(ctx context.Context, socketPath string, f Frame, opt SendOptions) error {
	if socketPath == "" {
		// Nothing is named, so there is nothing to dial and nothing that could
		// be listening: the peer is gone, on every platform. (A record with no
		// endpoint is how a process that left the rendezvous directory looks.)
		return fmt.Errorf("%w: no endpoint named", ErrPeerGone)
	}
	if opt.NoFollowSymlink && endpointIsSymlink(socketPath) {
		return fmt.Errorf("%w: %s is a symbolic link", ErrRefused, socketPath)
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = sendTimeout
	}
	sendCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := dialEndpoint(sendCtx, socketPath)
	if err != nil {
		return classifySendError(err)
	}
	defer conn.Close()

	pid, identity, ok := peerIdentity(conn)
	if !ok {
		return fmt.Errorf("%w: cannot read the peer's credentials", ErrRefused)
	}
	if err := verifyPeerIdentity(pid, identity, opt.ExpectPID); err != nil {
		return err
	}

	deadline := time.Now().Add(timeout)
	conn.SetWriteDeadline(deadline)
	if opt.KeyDir != "" {
		if token, ok := FindToken(socketPath, opt.KeyDir); ok {
			if err := writeFrame(conn, NewAuthFrame(token)); err != nil {
				return err
			}
		}
	}
	if err := writeFrame(conn, f); err != nil {
		return err
	}
	awaitPeerClose(conn, deadline)
	return nil
}

// awaitPeerClose half-closes our side and waits for the peer to close the
// connection.
//
// The wait is not politeness: the receiver reads our pid off the connection
// with LOCAL_PEERPID, and macOS answers ENOTCONN once the peer has closed, so a
// sender that hung up the instant its bytes were written could never be
// identified. Half-closing keeps the connection open; the receiver reads the end
// of its input, closes its side, and both sides finish promptly. The frame is
// written by then, so nothing here can fail the send.
func awaitPeerClose(conn endpointConn, deadline time.Time) {
	if err := conn.CloseWrite(); err != nil {
		return
	}
	conn.SetReadDeadline(deadline)
	io.Copy(io.Discard, conn)
}

// writeFrame writes one frame as one line.
func writeFrame(conn io.Writer, f Frame) error {
	line, err := f.Encode()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRefused, err)
	}
	if len(line)+1 > defaultMaxLine {
		return fmt.Errorf("%w: the frame is longer than a peer line", ErrRefused)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return classifySendError(err)
	}
	return nil
}

// classifySendError puts a transport failure into one of the three classes.
func classifySendError(err error) error {
	switch {
	case endpointGone(err):
		return fmt.Errorf("%w: %v", ErrPeerGone, err)
	case endpointBusy(err), isTransient(err):
		return fmt.Errorf("%w: %v", ErrTransient, err)
	}
	return err
}

// isTransient reports a deadline or a would-block.
func isTransient(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, syscall.EAGAIN) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

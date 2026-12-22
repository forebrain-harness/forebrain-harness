//go:build windows

package browser

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"net"
	"time"
)

// authTimeout bounds how long a new loopback connection has to identify itself
// with the record's token before it is closed.
const authTimeout = 5 * time.Second

// authMessage is the first frame a Windows host sends on a loopback connection.
type authMessage struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

// tcpListener is the Windows endpoint: a loopback TCP port plus the random
// token written into the record, since a loopback connection carries no peer
// identity. The named-pipe transport that pkg/peer already implements for its
// own protocol is left to a later version (plan 547 maintenance notes).
type tcpListener struct {
	ln    net.Listener
	token string
}

// bufferedConn hands the connection on with the reader the auth line was read
// through: that buffer may already hold the host's first frame.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// Accept hands over connections until the listener closes. A connection whose
// first frame is not the record's token is closed and skipped.
func (l *tcpListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return nil, err
		}
		authorized, err := l.authorize(conn)
		if err != nil || authorized == nil {
			_ = conn.Close()
			continue
		}
		return authorized, nil
	}
}

// authorize reads the auth line and decides whether the connection carries the
// token, returning the connection wrapped with the buffer the line was read
// through.
func (l *tcpListener) authorize(conn net.Conn) (net.Conn, error) {
	_ = conn.SetReadDeadline(time.Now().Add(authTimeout))
	br := bufio.NewReader(conn)
	msg, err := Decode(br)
	if err != nil {
		return nil, err
	}
	if FrameType(msg) != "auth" {
		return nil, errors.New("browser: first frame is not auth")
	}
	auth, err := FrameInto[authMessage](msg)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(auth.Token), []byte(l.token)) != 1 {
		return nil, errors.New("browser: auth token does not match")
	}
	_ = conn.SetReadDeadline(time.Time{})
	return bufferedConn{Conn: conn, r: br}, nil
}

// checkPeerUID has no meaning on a loopback connection: the Windows transport
// admits on the record's token instead of a kernel-reported uid.
func checkPeerUID(*net.UnixConn, int) bool { return false }

// Addr is the loopback address, which is what a registration record carries.
func (l *tcpListener) Addr() string { return l.ln.Addr().String() }

// Close stops listening. A TCP port has no file to remove.
func (l *tcpListener) Close() error { return l.ln.Close() }

// listen creates this process's loopback endpoint.
func listen(dir string, pid int, token string) (Listener, error) {
	if pid <= 0 {
		return nil, errors.New("browser: endpoint needs a positive pid")
	}
	if token == "" {
		return nil, errors.New("browser: the loopback transport needs a token")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &tcpListener{ln: ln, token: token}, nil
}

// dialEndpoint connects to the loopback port a record names and identifies
// itself with its token.
func dialEndpoint(rec Record) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", rec.Endpoint, dialTimeout)
	if err != nil {
		return nil, err
	}
	if err := Encode(conn, authMessage{Type: "auth", Token: rec.Token}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

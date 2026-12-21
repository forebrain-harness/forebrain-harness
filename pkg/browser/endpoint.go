// The harness's endpoint: the local transport a host relay dials to reach a
// running harness process. On unix it is a Unix domain socket in the home's
// run/browser directory, owner-only, whose accepted connections must come from
// this user's processes. On Windows it is a loopback TCP port whose first
// message must carry the record's random token.
package browser

import (
	"net"
	"time"
)

// Listener is one harness process's end of the browser bridge.
type Listener interface {
	// Accept hands over connections that passed the peer check; a connection
	// that does not is closed and skipped.
	Accept() (net.Conn, error)
	// Addr is what goes in Record.Endpoint.
	Addr() string
	// Close stops listening and removes the socket file.
	Close() error
}

// maxSocketPath is the longest socket path unix accepts (103 bytes of path plus
// the terminating NUL, the same limit pkg/peer works under). A home deep
// enough to cross it is refused with a message naming FOREBRAIN_HOME rather
// than a bare "invalid argument" from the kernel.
const maxSocketPath = 103

// dialTimeout bounds how long the host waits for a harness's socket to accept
// a connection: a harness that is shutting down may hold the socket a moment.
const dialTimeout = 2 * time.Second

// Listen builds this process's endpoint in dir: <pid>.sock on unix, a loopback
// TCP port on Windows (with token as the per-process secret).
func Listen(dir string, pid int, token string) (Listener, error) {
	return listen(dir, pid, token)
}

// DialEndpoint connects to the harness a record names, completing the
// transport's own admission step (the token line on Windows).
func DialEndpoint(rec Record) (net.Conn, error) {
	return dialEndpoint(rec)
}

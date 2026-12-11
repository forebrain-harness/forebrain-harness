//go:build windows

package peer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The local transport on Windows is a named pipe in message mode with
// overlapped I/O managed here rather than through os.File, because the
// protocol needs three things os.File cannot give: the kernel's answer to who
// is on the other end, a read that can be cancelled without leaving a pending
// OVERLAPPED behind, and a zero-length message as the "I am done writing"
// signal that stands in for a Unix half-close.

var (
	modAdvapi32 = windows.NewLazySystemDLL("advapi32.dll")

	// ImpersonateNamedPipeClient is not wrapped by x/sys/windows; the pipe
	// server needs it to learn which user its client is.
	procImpersonateNamedPipeClient = modAdvapi32.NewProc("ImpersonateNamedPipeClient")
	procConvertSDDL                = modAdvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")

	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procWaitNamedPipe = modKernel32.NewProc("WaitNamedPipeW")
)

const (
	// sddlRevision is SDDL_REVISION_1.
	sddlRevision = 1
	// pipeBuffer is the size of one pipe instance's buffers, both ways. A
	// frame is at most defaultMaxLine, and one read is one message.
	pipeBuffer = 64 << 10
	// pipeBusyWait is how long one wait for a free pipe instance lasts before
	// the dial looks again.
	pipeBusyWait = 200 * time.Millisecond
)

// errListenerClosed is what Accept answers once Close has been called.
var errListenerClosed = errors.New("peer: the listener is closed")

// currentProcessSID is the user SID of this process's own token.
func currentProcessSID() (*windows.SID, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

// processSID is the user of the process pid, read from that process's own
// token. A process this user may not open answers with an error, which is a
// refusal and not an identity.
func processSID(pid uint32) (*windows.SID, error) {
	if pid == 0 {
		return nil, errors.New("peer: no process to name")
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

// impersonatedSID is the user of the client on the other end of a pipe this
// process serves, read by impersonating that client. Impersonation is per OS
// thread, so the calls that make it and undo it must not be split across
// threads.
//
// It only answers for a client that asked for identification-level security
// quality of service — which is what dialEndpoint asks for — and then it
// answers before any message has been read, so a server can refuse a foreign
// peer before it serves anything. A client that asked for nothing cannot be
// impersonated until the server has read from the pipe.
func impersonatedSID(handle windows.Handle) (*windows.SID, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	r1, _, e1 := procImpersonateNamedPipeClient.Call(uintptr(handle))
	if r1 == 0 {
		return nil, e1
	}
	defer windows.RevertToSelf()

	thread, err := windows.GetCurrentThread()
	if err != nil {
		return nil, err
	}
	var token windows.Token
	if err := windows.OpenThreadToken(thread, windows.TOKEN_QUERY, true, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

// ownerOnlyPipeSecurity is the security attributes a listening pipe gets: a
// DACL that lets this user alone open it. The pipe namespace is global, so
// without it any user on the machine could connect to a name they guessed.
func ownerOnlyPipeSecurity() (*windows.SecurityAttributes, error) {
	sid, err := currentProcessSID()
	if err != nil {
		return nil, err
	}
	sddl, err := windows.UTF16PtrFromString("D:P(A;;GA;;;" + sid.String() + ")")
	if err != nil {
		return nil, err
	}
	var descriptor *windows.SECURITY_DESCRIPTOR
	var size uint32
	r1, _, e1 := procConvertSDDL.Call(
		uintptr(unsafe.Pointer(sddl)),
		sddlRevision,
		uintptr(unsafe.Pointer(&descriptor)),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 {
		return nil, e1
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}, nil
}

// ownerOnlyACL is the DACL of a file only this user may reach: one entry, this
// user's SID, everything.
func ownerOnlyACL() (*windows.ACL, error) {
	sid, err := currentProcessSID()
	if err != nil {
		return nil, err
	}
	return windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValue(unsafe.Pointer(sid)),
		},
	}}, nil)
}

// pipeInstance is one pipe handle with the event its overlapped operations
// signal.
type pipeInstance struct {
	handle windows.Handle
	event  windows.Handle
}

func (i *pipeInstance) close() {
	if i == nil {
		return
	}
	windows.CloseHandle(i.handle)
	windows.CloseHandle(i.event)
}

// newPipeInstance creates an instance of the pipe called name. The first
// instance a listener creates claims the name: with FILE_FLAG_FIRST_PIPE_INSTANCE
// a name another process already holds answers ERROR_ACCESS_DENIED, which is
// what tells Listen the name is taken.
func newPipeInstance(name string, sa *windows.SecurityAttributes, first bool) (*pipeInstance, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	handle, err := windows.CreateNamedPipe(
		namePtr,
		flags,
		windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES,
		pipeBuffer,
		pipeBuffer,
		0,
		sa,
	)
	if err != nil {
		return nil, err
	}
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	return &pipeInstance{handle: handle, event: event}, nil
}

// pipeConn is one named pipe connection seen through endpointConn.
//
// Every operation on the handle is serialised by io, and Close cancels what is
// in flight before it takes that lock, so a blocked read returns instead of
// waiting on a handle that is about to be closed.
type pipeConn struct {
	handle windows.Handle
	event  windows.Handle
	// server is true for the accepting end: it names its peer by impersonating
	// it, while a client names the server through the server's pid.
	server bool

	io     sync.Mutex
	mu     sync.Mutex
	closed bool
	// readDeadline and writeDeadline are absolute; the zero time means none.
	readDeadline  time.Time
	writeDeadline time.Time
}

func (c *pipeConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// await waits for the operation started with overlapped to finish, or for the
// deadline to pass — in which case the operation is cancelled and the
// cancellation is waited out, so no OVERLAPPED is left pending behind a
// handle the caller is about to reuse.
func (c *pipeConn) await(overlapped *windows.Overlapped, deadline time.Time) (uint32, error) {
	wait := uint32(windows.INFINITE)
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		wait = uint32(remaining.Milliseconds())
	}
	event, err := windows.WaitForSingleObject(c.event, wait)
	if err != nil {
		return 0, err
	}
	if event == uint32(windows.WAIT_TIMEOUT) {
		if err := windows.CancelIoEx(c.handle, overlapped); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			return 0, err
		}
		var cancelled uint32
		if err := windows.GetOverlappedResult(c.handle, overlapped, &cancelled, true); err != nil &&
			!errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return 0, err
		}
		return 0, os.ErrDeadlineExceeded
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(c.handle, overlapped, &transferred, false); err != nil {
		return 0, err
	}
	return transferred, nil
}

// Read reads one message. In message mode a read returns at most one message,
// so a caller that wants a line reads until it has one; a message longer than
// the buffer is returned in pieces (ERROR_MORE_DATA) and the next read
// continues it.
//
// A completed read of no bytes is the peer's zero-length message — the "I am
// done writing" signal a Unix half-close sends — and reads as io.EOF, as does
// a pipe the other end has closed.
func (c *pipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.io.Lock()
	defer c.io.Unlock()
	if c.isClosed() {
		return 0, os.ErrClosed
	}
	c.mu.Lock()
	deadline := c.readDeadline
	c.mu.Unlock()

	if err := windows.ResetEvent(c.event); err != nil {
		return 0, err
	}
	overlapped := &windows.Overlapped{HEvent: c.event}
	var read uint32
	err := windows.ReadFile(c.handle, p, &read, overlapped)
	switch {
	case err == nil:
		if read == 0 {
			return 0, io.EOF
		}
		return int(read), nil
	case errors.Is(err, windows.ERROR_MORE_DATA):
		return int(read), nil
	case errors.Is(err, windows.ERROR_BROKEN_PIPE):
		return 0, io.EOF
	case !errors.Is(err, windows.ERROR_IO_PENDING):
		return 0, err
	}

	transferred, err := c.await(overlapped, deadline)
	switch {
	case err == nil:
		if transferred == 0 {
			return 0, io.EOF
		}
		return int(transferred), nil
	case errors.Is(err, windows.ERROR_MORE_DATA):
		return int(transferred), nil
	case errors.Is(err, windows.ERROR_BROKEN_PIPE):
		return 0, io.EOF
	default:
		return 0, err
	}
}

// Write writes one message: in message mode one write is one message, which
// is what keeps a frame's bytes from being interleaved with another frame's.
func (c *pipeConn) Write(p []byte) (int, error) {
	return c.write(p, false)
}

// CloseWrite sends the zero-length message that stands in for a Unix
// half-close: the peer reads the end of our output and its own side stays
// open, so it can still answer before the connection goes away.
func (c *pipeConn) CloseWrite() error {
	_, err := c.write(nil, true)
	return err
}

func (c *pipeConn) write(p []byte, allowEmpty bool) (int, error) {
	if len(p) == 0 && !allowEmpty {
		return 0, nil
	}
	c.io.Lock()
	defer c.io.Unlock()
	if c.isClosed() {
		return 0, os.ErrClosed
	}
	c.mu.Lock()
	deadline := c.writeDeadline
	c.mu.Unlock()

	if err := windows.ResetEvent(c.event); err != nil {
		return 0, err
	}
	overlapped := &windows.Overlapped{HEvent: c.event}
	var written uint32
	err := windows.WriteFile(c.handle, p, &written, overlapped)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		if written, err = c.await(overlapped, deadline); err != nil {
			return 0, err
		}
	}
	if int(written) != len(p) {
		return int(written), io.ErrShortWrite
	}
	return int(written), nil
}

// Close cancels whatever this connection is waiting on, then closes it.
func (c *pipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	// Cancelling first is what lets a blocked read or write return; taking io
	// afterwards is what keeps the handle from being closed under it.
	if err := windows.CancelIoEx(c.handle, nil); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
		// Nothing to do about it: closing still tears the connection down.
		_ = err
	}
	c.io.Lock()
	defer c.io.Unlock()
	err := windows.CloseHandle(c.handle)
	if eventErr := windows.CloseHandle(c.event); err == nil {
		err = eventErr
	}
	return err
}

func (c *pipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readDeadline = t
	return nil
}

func (c *pipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writeDeadline = t
	return nil
}

// peerIdentity is who the kernel says is on the other end: its pid, and this
// machine's user identity for it — the user SID.
//
// The two ends ask differently because Windows answers differently. A server
// impersonates its client. A client cannot impersonate the server (the call
// answers "Incorrect function"), so it takes the pid the kernel names for the
// server and reads that process's own token; a process this user may not open
// fails, which is a refusal rather than an identity.
func (c *pipeConn) peerIdentity() (int, string, bool) {
	c.io.Lock()
	defer c.io.Unlock()
	if c.isClosed() {
		return 0, "", false
	}
	var pid uint32
	var sid *windows.SID
	var err error
	if c.server {
		if err = windows.GetNamedPipeClientProcessId(c.handle, &pid); err == nil {
			sid, err = impersonatedSID(c.handle)
		}
	} else {
		if err = windows.GetNamedPipeServerProcessId(c.handle, &pid); err == nil {
			sid, err = processSID(pid)
		}
	}
	if err != nil || sid == nil || pid == 0 {
		return 0, "", false
	}
	return int(pid), sid.String(), true
}

// pipeListener accepts pipe connections until it is closed.
type pipeListener struct {
	name string
	sa   *windows.SecurityAttributes
	// stop is signalled by Close; an Accept waiting for a connection waits on
	// it as well, so closing never leaves one blocked.
	stop windows.Handle

	mu      sync.Mutex
	pending *pipeInstance
	closed  bool
}

// Accept hands over one connection. The instance that accepted it belongs to
// the connection from then on; the next Accept creates a fresh one, so a
// connection never shares a handle with the next accept.
func (l *pipeListener) Accept() (endpointConn, error) {
	instance, err := l.instance()
	if err != nil {
		return nil, err
	}
	conn, err := l.connect(instance)
	if err != nil {
		instance.close()
		return nil, err
	}
	return conn, nil
}

// instance is the pipe instance this accept waits on: the one created ahead of
// time when the listener was made, or a fresh one.
func (l *pipeListener) instance() (*pipeInstance, error) {
	l.mu.Lock()
	pending := l.pending
	l.pending = nil
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return nil, errListenerClosed
	}
	if pending != nil {
		return pending, nil
	}
	return newPipeInstance(l.name, l.sa, false)
}

// connect waits for a client on instance, or for Close.
func (l *pipeListener) connect(instance *pipeInstance) (endpointConn, error) {
	overlapped := &windows.Overlapped{HEvent: instance.event}
	err := windows.ConnectNamedPipe(instance.handle, overlapped)
	switch {
	case err == nil, errors.Is(err, windows.ERROR_PIPE_CONNECTED):
		return &pipeConn{handle: instance.handle, event: instance.event, server: true}, nil
	case !errors.Is(err, windows.ERROR_IO_PENDING):
		return nil, err
	}
	event, err := windows.WaitForMultipleObjects([]windows.Handle{instance.event, l.stop}, false, windows.INFINITE)
	if err != nil {
		return nil, err
	}
	if event == uint32(windows.WAIT_OBJECT_0)+1 {
		// Closed while waiting: cancel, and wait the cancellation out so the
		// instance's OVERLAPPED is not left pending behind a closing handle.
		if err := windows.CancelIoEx(instance.handle, overlapped); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			return nil, err
		}
		var cancelled uint32
		if err := windows.GetOverlappedResult(instance.handle, overlapped, &cancelled, true); err != nil &&
			!errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return nil, err
		}
		return nil, errListenerClosed
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(instance.handle, overlapped, &transferred, false); err != nil {
		return nil, err
	}
	return &pipeConn{handle: instance.handle, event: instance.event, server: true}, nil
}

// Close stops accepting. An Accept already waiting is released; the instance
// nobody took is closed here.
func (l *pipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	pending := l.pending
	l.pending = nil
	l.mu.Unlock()

	err := windows.SetEvent(l.stop)
	pending.close()
	if closeErr := windows.CloseHandle(l.stop); err == nil {
		err = closeErr
	}
	if descriptor := l.sa.SecurityDescriptor; descriptor != nil {
		windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(descriptor))))
	}
	return err
}

// listenEndpoint listens on the pipe called name. The first instance is
// created here, so a name another process already holds fails now and Listen
// can look for another one.
func listenEndpoint(name string) (endpointListener, error) {
	sa, err := ownerOnlyPipeSecurity()
	if err != nil {
		return nil, err
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(sa.SecurityDescriptor))))
		return nil, err
	}
	instance, err := newPipeInstance(name, sa, true)
	if err != nil {
		windows.CloseHandle(stop)
		windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(sa.SecurityDescriptor))))
		return nil, err
	}
	return &pipeListener{name: name, sa: sa, stop: stop, pending: instance}, nil
}

// openPipeOnce opens the client end of the pipe called name, asking for the
// server's identity and nothing of its authority.
//
// The identification-level security quality of service is load-bearing: it is
// what lets the server name its client before it has read anything.
func openPipeOnce(name string) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(
		namePtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION,
		0,
	)
}

// dialEndpoint connects to the pipe called name. A pipe whose instances are
// all taken answers ERROR_PIPE_BUSY; it waits for one to free up until the
// caller's deadline, and a caller that names none gets the send budget.
func dialEndpoint(ctx context.Context, name string) (endpointConn, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(sendTimeout)
	}
	for {
		handle, err := openPipeOnce(name)
		if err == nil {
			event, err := windows.CreateEvent(nil, 0, 0, nil)
			if err != nil {
				windows.CloseHandle(handle)
				return nil, err
			}
			return &pipeConn{handle: handle, event: event}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 || ctx.Err() != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, os.ErrDeadlineExceeded
		}
		wait := pipeBusyWait
		if remaining < wait {
			wait = remaining
		}
		waitForPipe(name, wait)
	}
}

// waitForPipe asks the kernel to wait until an instance of the pipe is free, for
// at most d. Where the call is not available the wait becomes a sleep, and the
// dial loop retries until its own deadline either way.
func waitForPipe(name string, d time.Duration) {
	if err := procWaitNamedPipe.Find(); err != nil {
		time.Sleep(d)
		return
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		time.Sleep(d)
		return
	}
	procWaitNamedPipe.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(d.Milliseconds()))
}

// endpointAlive answers whether something is listening on name. A pipe whose
// instances are all taken answers ERROR_PIPE_BUSY, which answers the question
// as well as an accepted connection does: someone is listening.
func endpointAlive(name string) bool {
	handle, err := openPipeOnce(name)
	if err == nil {
		windows.CloseHandle(handle)
		return true
	}
	return endpointBusy(err)
}

// endpointIsSymlink is always false: a pipe has no file to be a link to. What
// stands in for refusing a link is the identity check every send makes.
func endpointIsSymlink(string) bool { return false }

// endpointInUse reports that the name is already held: another process's first
// instance of it exists.
func endpointInUse(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }

// endpointGone reports that no pipe of that name exists.
func endpointGone(err error) bool { return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) }

// endpointBusy reports a pipe whose instances are all taken.
func endpointBusy(err error) bool { return errors.Is(err, windows.ERROR_PIPE_BUSY) }

// removeEndpoint does nothing: a pipe leaves no file behind once its handle is
// closed, so there is nothing to unlink.
func removeEndpoint(string) error { return nil }

// canonicalEndpoint is the pipe name itself. filepath.Abs would put the
// current drive in front of it and make the key file unfindable.
func canonicalEndpoint(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	return name, true
}

// sidecarEndpoint is an unused-looking alternate name beside name.
func sidecarEndpoint(name string) (string, bool) {
	base := strings.TrimSuffix(name, ".sock")
	suffix, err := randomHex(4)
	if err != nil {
		return "", false
	}
	return base + "-" + suffix + ".sock", true
}

// deadSidecars is empty: pipes leave no files, so no dead name can pile up.
func deadSidecars(string) []string { return nil }

// namespaceHash is the hash a pipe name carries in place of a directory.
func namespaceHash(seed string) string { return sha256Hex(seed)[:16] }

// endpointNamespace is the namespace this process's pipes are named in: the
// hash of the socket-directory override when one is set (which is how tests
// stay apart), and of this user's identity otherwise.
func endpointNamespace() string {
	if dir, ok := envValue(socketDirEnv); ok {
		return namespaceHash(dir)
	}
	return namespaceHash(selfIdentity())
}

// EndpointHasDirectory is false: an endpoint here is a name in the machine's
// pipe namespace, and what protects it is the pipe's own DACL plus the
// identity check, not a directory this user owns.
//
// A caller outside this package asks through this name, so a test in another
// package can tell where an endpoint lives before it arranges for one to
// fail.
func EndpointHasDirectory() bool { return false }

// endpointHasDirectory is this package's own spelling of the same question.
func endpointHasDirectory() bool { return EndpointHasDirectory() }

// restrictToOwner replaces a file's DACL with one that lets this user alone
// reach it, so a key file is as private on Windows as 0600 makes it elsewhere.
func restrictToOwner(path string) error {
	dacl, err := ownerOnlyACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("peer: cannot restrict %s to this user: %w", path, err)
	}
	return nil
}

// EndpointName is the pipe called base in the namespace: a pipe name carries
// the namespace hash, and an empty namespace means this process's own.
func EndpointName(namespace, base string) string {
	ns := endpointNamespace()
	if namespace != "" {
		ns = namespaceHash(namespace)
	}
	return `\\.\pipe\forebrain-` + ns + "-" + base
}

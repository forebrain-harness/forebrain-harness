//go:build windows

package peer

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These three cases are the primitives the Windows transport is built on, and
// nothing else in this package may be written before they hold:
//
//  1. the kernel names the peer's pid and user on a named pipe, from both ends;
//  2. a zero-length message reads back as a completed zero-byte read, which is
//     what stands in for a Unix half-close, and a closed pipe reads as EOF;
//  3. a read with a deadline returns os.ErrDeadlineExceeded and leaves the
//     handle usable, so a cancelled read leaves no pending OVERLAPPED behind.
//
// They talk to the pipe through x/sys/windows directly, so they prove the
// operating system rather than this package's own code.

var (
	modadvapi32 = windows.NewLazySystemDLL("advapi32.dll")

	procPrimitiveImpersonateNamedPipeClient = modadvapi32.NewProc("ImpersonateNamedPipeClient")
	procPrimitiveConvertSDDL                = modadvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")

	modkernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procPrimitiveWaitNamedPipe = modkernel32.NewProc("WaitNamedPipe")
)

// sddlRevision1 is SDDL_REVISION_1.
const sddlRevision1 = 1

// primitivePipeName is a pipe name no other process on this machine uses.
func primitivePipeName(t *testing.T) string {
	t.Helper()
	suffix, err := randomHex(4)
	if err != nil {
		t.Fatalf("randomHex: %v", err)
	}
	return `\\.\pipe\forebrain-primitive-` + strconv.Itoa(os.Getpid()) + "-" + suffix + ".sock"
}

// primitiveSelfSID is the user SID of this process's own token.
func primitiveSelfSID(t *testing.T) *windows.SID {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		t.Fatalf("OpenProcessToken: %v", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	return user.User.Sid
}

// primitiveOwnerOnlySA is the security attributes a listening pipe gets: a
// DACL that lets this user alone open it.
func primitiveOwnerOnlySA(t *testing.T) *windows.SecurityAttributes {
	t.Helper()
	sddl, err := windows.UTF16PtrFromString("D:P(A;;GA;;;" + primitiveSelfSID(t).String() + ")")
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	var descriptor *windows.SECURITY_DESCRIPTOR
	var size uint32
	r1, _, e1 := procPrimitiveConvertSDDL.Call(
		uintptr(unsafe.Pointer(sddl)),
		sddlRevision1,
		uintptr(unsafe.Pointer(&descriptor)),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 {
		t.Fatalf("ConvertStringSecurityDescriptorToSecurityDescriptorW: %v", e1)
	}
	t.Cleanup(func() { windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(descriptor)))) })
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
}

// primitiveCreatePipe listens on name in message mode with overlapped I/O, the
// shape the transport uses, and returns the handle and its event.
func primitiveCreatePipe(t *testing.T, name string, sa *windows.SecurityAttributes) (windows.Handle, windows.Handle) {
	t.Helper()
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	pipe, err := windows.CreateNamedPipe(
		namePtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES,
		64<<10,
		64<<10,
		0,
		sa,
	)
	if err != nil {
		t.Fatalf("CreateNamedPipe: %v", err)
	}
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		windows.CloseHandle(pipe)
		t.Fatalf("CreateEvent: %v", err)
	}
	t.Cleanup(func() {
		windows.CloseHandle(pipe)
		windows.CloseHandle(event)
	})
	return pipe, event
}

// primitiveBeginAccept starts accepting on pipe. A connection that is already
// there, and one that arrives later, are both answered by primitiveFinishAccept.
func primitiveBeginAccept(t *testing.T, pipe, event windows.Handle) *windows.Overlapped {
	t.Helper()
	overlapped := &windows.Overlapped{HEvent: event}
	err := windows.ConnectNamedPipe(pipe, overlapped)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		t.Fatalf("ConnectNamedPipe: %v", err)
	}
	return overlapped
}

// primitiveFinishAccept waits for the connection primitiveBeginAccept started.
func primitiveFinishAccept(t *testing.T, pipe, event windows.Handle, overlapped *windows.Overlapped) {
	t.Helper()
	if _, err := windows.WaitForSingleObject(event, 5000); err != nil {
		t.Fatalf("waiting for the connection: %v", err)
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(pipe, overlapped, &transferred, false); err != nil {
		t.Fatalf("GetOverlappedResult after ConnectNamedPipe: %v", err)
	}
}

// primitiveDial opens the client end. withSQOS asks for the server's identity
// and nothing of its authority, which is what the protocol's client does.
func primitiveDial(t *testing.T, name string, withSQOS bool) (windows.Handle, windows.Handle) {
	t.Helper()
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	attributes := uint32(windows.FILE_FLAG_OVERLAPPED)
	if withSQOS {
		attributes |= windows.SECURITY_SQOS_PRESENT | windows.SECURITY_IDENTIFICATION
	}
	for attempt := 0; attempt < 50; attempt++ {
		pipe, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			attributes,
			0,
		)
		if err == nil {
			event, err := windows.CreateEvent(nil, 0, 0, nil)
			if err != nil {
				windows.CloseHandle(pipe)
				t.Fatalf("CreateEvent: %v", err)
			}
			t.Cleanup(func() {
				windows.CloseHandle(pipe)
				windows.CloseHandle(event)
			})
			return pipe, event
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			t.Fatalf("CreateFile: %v", err)
		}
		if r1, _, e1 := procPrimitiveWaitNamedPipe.Call(uintptr(unsafe.Pointer(namePtr)), 1000); r1 == 0 {
			t.Fatalf("WaitNamedPipe: %v", e1)
		}
	}
	t.Fatal("the pipe never became free")
	return windows.InvalidHandle, windows.InvalidHandle
}

// primitiveWrite writes one message: in message mode one write is one message,
// and a write of no bytes is a zero-length message.
func primitiveWrite(t *testing.T, pipe, event windows.Handle, data []byte) {
	t.Helper()
	if err := windows.ResetEvent(event); err != nil {
		t.Fatalf("ResetEvent: %v", err)
	}
	overlapped := &windows.Overlapped{HEvent: event}
	var written uint32
	err := windows.WriteFile(pipe, data, &written, overlapped)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		if _, err := windows.WaitForSingleObject(event, 5000); err != nil {
			t.Fatalf("waiting for the write: %v", err)
		}
		if err := windows.GetOverlappedResult(pipe, overlapped, &written, false); err != nil {
			t.Fatalf("GetOverlappedResult after WriteFile: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("WriteFile(%d bytes): %v", len(data), err)
	}
	if int(written) != len(data) {
		t.Fatalf("WriteFile wrote %d of %d bytes", written, len(data))
	}
}

// primitiveRead reads one message with the mapping the transport needs: a
// completed read of no bytes is the peer's zero-length "I am done" message and
// reads as io.EOF, a broken pipe is io.EOF, ERROR_MORE_DATA is a message that
// filled the buffer, and a passed deadline is os.ErrDeadlineExceeded with the
// cancellation already landed.
func primitiveRead(t *testing.T, pipe, event windows.Handle, buf []byte, deadline time.Time) (int, error) {
	t.Helper()
	if err := windows.ResetEvent(event); err != nil {
		t.Fatalf("ResetEvent: %v", err)
	}
	overlapped := &windows.Overlapped{HEvent: event}
	var read uint32
	err := windows.ReadFile(pipe, buf, &read, overlapped)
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

	wait := uint32(windows.INFINITE)
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		wait = uint32(remaining.Milliseconds())
	}
	waited, err := windows.WaitForSingleObject(event, wait)
	if err != nil {
		return 0, err
	}
	if waited == uint32(windows.WAIT_TIMEOUT) {
		if err := windows.CancelIoEx(pipe, overlapped); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			return 0, err
		}
		var cancelled uint32
		if err := windows.GetOverlappedResult(pipe, overlapped, &cancelled, true); err != nil &&
			!errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return 0, err
		}
		return 0, os.ErrDeadlineExceeded
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(pipe, overlapped, &transferred, false); err != nil {
		switch {
		case errors.Is(err, windows.ERROR_MORE_DATA):
			return int(transferred), nil
		case errors.Is(err, windows.ERROR_BROKEN_PIPE):
			return 0, io.EOF
		default:
			return 0, err
		}
	}
	if transferred == 0 {
		return 0, io.EOF
	}
	return int(transferred), nil
}

// primitiveTryPeerSID is the SID of whoever is on the other end of pipe, read
// by impersonating them. Impersonation is per OS thread, so the calls that
// make it and undo it must not be split across threads.
//
// Windows refuses this on a client handle ("Incorrect function", before and
// after a message has crossed), so a client names the server through
// primitiveServerProcessSID instead. On a server handle it answers at once —
// but only for a client that asked for identification-level security quality
// of service; a plain client answers "Unable to impersonate using a named pipe
// until data has been read from that pipe" until the server has read from it.
func primitiveTryPeerSID(pipe windows.Handle) (*windows.SID, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	r1, _, e1 := procPrimitiveImpersonateNamedPipeClient.Call(uintptr(pipe))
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

// primitiveProcessSID is the user of the process pid, read from that process's
// own token. A process this user may not open answers with an error, which is
// a refusal and not an identity.
func primitiveProcessSID(pid uint32) (*windows.SID, error) {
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

// primitiveServerProcessSID is the user of the process that owns the pipe
// instance this handle is connected to: the pid the kernel names for it, and
// that process's own token.
func primitiveServerProcessSID(pipe windows.Handle) (*windows.SID, error) {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(pipe, &pid); err != nil {
		return nil, err
	}
	if pid == 0 {
		return nil, errors.New("the pipe names no server process")
	}
	return primitiveProcessSID(pid)
}

// probeIdentity records what one end of a pipe can say about the other.
func probeIdentity(t *testing.T, what string, pipe windows.Handle, self *windows.SID) {
	t.Helper()
	sid, err := primitiveTryPeerSID(pipe)
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	if !windows.EqualSid(sid, self) {
		t.Errorf("%s: peer SID %s, want %s", what, sid.String(), self.String())
	}
}

// primitiveConnectedPipe is a pipe with a client on it, the starting point of
// every primitive below.
func primitiveConnectedPipe(t *testing.T, withSQOS bool) (server, serverEvent, client, clientEvent windows.Handle) {
	t.Helper()
	name := primitivePipeName(t)
	server, serverEvent = primitiveCreatePipe(t, name, primitiveOwnerOnlySA(t))
	accept := primitiveBeginAccept(t, server, serverEvent)
	client, clientEvent = primitiveDial(t, name, withSQOS)
	primitiveFinishAccept(t, server, serverEvent, accept)
	return server, serverEvent, client, clientEvent
}

func TestWindowsPipeProvesThePeerPIDAndUser(t *testing.T) {
	self := primitiveSelfSID(t)
	server, serverEvent, client, clientEvent := primitiveConnectedPipe(t, true)

	var clientPID uint32
	if err := windows.GetNamedPipeClientProcessId(server, &clientPID); err != nil {
		t.Fatalf("GetNamedPipeClientProcessId: %v", err)
	}
	if int(clientPID) != os.Getpid() {
		t.Fatalf("the server sees client pid %d, want %d", clientPID, os.Getpid())
	}
	var serverPID uint32
	if err := windows.GetNamedPipeServerProcessId(client, &serverPID); err != nil {
		t.Fatalf("GetNamedPipeServerProcessId: %v", err)
	}
	if int(serverPID) != os.Getpid() {
		t.Fatalf("the client sees server pid %d, want %d", serverPID, os.Getpid())
	}

	// The server names its peer by impersonating it, and can do so before any
	// message has crossed: that is what lets a server refuse a foreign peer
	// before it serves anything.
	probeIdentity(t, "server, before any read", server, self)

	// The client names the server through the pid the kernel gives it and that
	// process's own token.
	if sid, err := primitiveServerProcessSID(client); err != nil {
		t.Fatalf("the client could not name the server's process: %v", err)
	} else if !windows.EqualSid(sid, self) {
		t.Fatalf("the client sees server SID %s, want %s", sid.String(), self.String())
	}

	// Both routes still answer once a message has crossed.
	buf := make([]byte, 4096)
	primitiveWrite(t, client, clientEvent, []byte("from the client\n"))
	if n, err := primitiveRead(t, server, serverEvent, buf, time.Now().Add(5*time.Second)); err != nil ||
		string(buf[:n]) != "from the client\n" {
		t.Fatalf("the server did not read the client's message: %d bytes, %v", n, err)
	}
	probeIdentity(t, "server, after a read", server, self)
	if sid, err := primitiveServerProcessSID(client); err != nil || !windows.EqualSid(sid, self) {
		t.Fatalf("the client lost the server's identity after a read: %v", err)
	}
}

// TestWindowsPipeIdentityNeedsTheClientSQOS pins why the protocol's client
// asks for identification-level security quality of service: without it the
// server cannot name its peer until it has read from the pipe, and a server
// that has to read first has already accepted the connection.
func TestWindowsPipeIdentityNeedsTheClientSQOS(t *testing.T) {
	self := primitiveSelfSID(t)
	server, serverEvent, client, clientEvent := primitiveConnectedPipe(t, false)

	if _, err := primitiveTryPeerSID(server); err == nil {
		t.Fatal("a plain client could be impersonated before any read; the server no longer needs the client's SQOS")
	}
	buf := make([]byte, 4096)
	primitiveWrite(t, client, clientEvent, []byte("from the client\n"))
	if _, err := primitiveRead(t, server, serverEvent, buf, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("the server did not read the client's message: %v", err)
	}
	probeIdentity(t, "server, after a read, plain client", server, self)
}

// TestWindowsPipeProcessTokenRefusesAPidThatIsGone is the other half of the
// client's route: a pid that names no process must produce an error, so a pipe
// left behind by a dead process cannot be made to yield an identity.
func TestWindowsPipeProcessTokenRefusesAPidThatIsGone(t *testing.T) {
	if _, err := primitiveProcessSID(0xffffffff); err == nil {
		t.Fatal("a pid that names no process produced a token")
	}
}

func TestWindowsPipeZeroLengthMessageIsEOF(t *testing.T) {
	server, serverEvent, client, clientEvent := primitiveConnectedPipe(t, true)

	message := []byte("{\"type\":\"user\"}\n")
	primitiveWrite(t, client, clientEvent, message)
	primitiveWrite(t, client, clientEvent, nil)

	buf := make([]byte, 4096)
	n, err := primitiveRead(t, server, serverEvent, buf, time.Now().Add(5*time.Second))
	if err != nil || string(buf[:n]) != string(message) {
		t.Fatalf("first read = %d bytes, %v; want the message", n, err)
	}
	if _, err := primitiveRead(t, server, serverEvent, buf, time.Now().Add(5*time.Second)); !errors.Is(err, io.EOF) {
		t.Fatalf("the zero-length message read back as %v, want io.EOF", err)
	}

	// The server is gone: the client reads the end of the pipe as io.EOF, not
	// as a transport error.
	if err := windows.CloseHandle(server); err != nil {
		t.Fatalf("CloseHandle: %v", err)
	}
	if _, err := primitiveRead(t, client, clientEvent, buf, time.Now().Add(5*time.Second)); !errors.Is(err, io.EOF) {
		t.Fatalf("reading a closed pipe = %v, want io.EOF", err)
	}
}

func TestWindowsPipeDeadline(t *testing.T) {
	server, serverEvent, client, clientEvent := primitiveConnectedPipe(t, true)

	buf := make([]byte, 4096)
	start := time.Now()
	if _, err := primitiveRead(t, client, clientEvent, buf, time.Now().Add(100*time.Millisecond)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a read past its deadline = %v, want os.ErrDeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the deadline took %v to land", elapsed)
	}

	// The cancellation landed: the same handle still reads what the server
	// sends it.
	primitiveWrite(t, server, serverEvent, []byte("still here\n"))
	if n, err := primitiveRead(t, client, clientEvent, buf, time.Now().Add(5*time.Second)); err != nil ||
		string(buf[:n]) != "still here\n" {
		t.Fatalf("the handle did not survive the deadline: %d bytes, %v", n, err)
	}
}

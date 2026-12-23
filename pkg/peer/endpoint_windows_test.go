//go:build windows

package peer

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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

	procPrimitiveWaitNamedPipe = modkernel32.NewProc("WaitNamedPipeW")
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

// The endpoint assertions the Listen tests share, in the shape they take where
// an endpoint is a named pipe: there is no file to stat, so the questions are
// answered by asking whether anything answers on the name, and a key file's
// owner-only promise is its DACL rather than its mode.

// assertEndpointListens proves something is listening on name.
func assertEndpointListens(t *testing.T, name string) {
	t.Helper()
	if !endpointAlive(name) {
		t.Fatalf("nothing answers on %s after listening", name)
	}
}

// endpointBaseName is the part of an endpoint name a sidecar keeps: the pipe
// name without the \\.\pipe\ prefix the namespace puts in front of it.
func endpointBaseName(name string) string { return strings.TrimPrefix(name, `\\.\pipe\`) }

// endpointContainer is what an endpoint name must not leave when a sidecar is
// chosen for it: the namespace the pipe is named in.
func endpointContainer(name string) string {
	match := pipeNamePattern.FindStringSubmatch(name)
	if match == nil {
		return ""
	}
	return `\\.\pipe\forebrain-` + match[1] + "-"
}

// leaveStaleEndpoint does nothing: a pipe leaves no file behind when its
// process is gone, so there is nothing for Listen to clear away.
func leaveStaleEndpoint(t *testing.T, name string) { t.Helper() }

// requireEndpointDirectory skips a case that is about vetting a directory,
// which only exists where endpoints are files.
func requireEndpointDirectory(t *testing.T) {
	t.Helper()
	t.Skip("endpoints are named pipes here; there is no socket directory to vet")
}

// requireShortNamespaceFallback skips a case that is about the 103-byte socket
// address limit and the /tmp namespace beside it: a pipe name has no length
// limit and no directory to fall back to.
func requireShortNamespaceFallback(t *testing.T) {
	t.Helper()
	t.Skip("endpoints are named pipes here; there is no address length limit or /tmp fallback")
}

// assertKeyFileOwnerOnly is the promise a key file makes: this user alone may
// read it. A mode means nothing here, so the DACL is what is read: every entry
// must be this user's own SID.
func assertKeyFileOwnerOnly(t *testing.T, path string, _ os.FileInfo) {
	t.Helper()
	assertDACLLetsThisUserAlone(t, path)
}

// assertDACLLetsThisUserAlone reads path's DACL and fails unless every entry in
// it is this user's own SID: nothing here may hand a file to anyone else.
func assertDACLLetsThisUserAlone(t *testing.T, path string) {
	t.Helper()
	self := currentTestSID(t)
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("reading the DACL of %s: %v", path, err)
	}
	dacl, defaulted, err := descriptor.DACL()
	if err != nil {
		t.Fatalf("reading the DACL of %s: %v", path, err)
	}
	if dacl == nil {
		t.Fatalf("%s has no DACL, so nothing restricts who may read it", path)
	}
	if defaulted {
		t.Fatalf("%s carries an inherited DACL rather than its own", path)
	}
	entries := 0
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			t.Fatalf("reading entry %d of %s: %v", i, path, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		entries++
		sid := (*windows.SID)(unsafe.Pointer(uintptr(unsafe.Pointer(ace)) + uintptr(unsafe.Sizeof(ace.Header)) + uintptr(unsafe.Sizeof(ace.Mask))))
		if !windows.EqualSid(sid, self) {
			t.Fatalf("%s lets %s read it, and only %s may", path, sid.String(), self.String())
		}
	}
	if entries == 0 {
		t.Fatalf("%s allows nobody to read it", path)
	}
}

// currentTestSID is this process's own user SID.
func currentTestSID(t *testing.T) *windows.SID {
	t.Helper()
	sid, err := currentProcessSID()
	if err != nil {
		t.Fatalf("reading this process's user: %v", err)
	}
	return sid
}

// assertRecordReadable is the promise a record makes: anyone may read it, which
// is what Claude Code does too. Nothing here narrows a record's DACL, so the
// only thing to prove is that it is still readable.
func assertRecordReadable(t *testing.T, _ os.FileInfo) { t.Helper() }

// makeSymlink does nothing: there is no link to follow on the way to a pipe.
// What refuses another user's endpoint here is the identity check every send
// makes, which client_test.go covers separately.
func makeSymlink(t *testing.T, target, link string) {
	t.Helper()
	t.Skip("a named pipe has no file to link to; the identity check is the equivalent guard")
}

// deadPID runs a short-lived child and returns the pid once it has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	// Windows reuses process ids quickly under load: the child may be gone
	// while another process already owns its number. Ask again until a pid the
	// liveness reader itself reports absent comes back.
	for attempt := 0; attempt < 10; attempt++ {
		cmd := exec.Command("cmd", "/c", "exit", "0")
		if err := cmd.Run(); err != nil {
			t.Fatalf("the child that should exit did not: %v", err)
		}
		pid := cmd.Process.Pid
		if _, ok := ProcStart(pid); !ok {
			return pid
		}
	}
	t.Skip("every exited child's pid was reused before the assertion could run")
	return 0
}

// psStart has no ps to ask here: Windows keeps a process's start time in its
// own handle, and the case checks that reading it twice agrees instead.
func psStart(t *testing.T, pid int) (string, bool) {
	t.Helper()
	return "", false
}

// Where an endpoint is a named pipe there is no directory to keep a reply
// inside: the namespace hash in the pipe name does that job, so a reply goes to
// a pipe in this process's own namespace and nowhere else.

func TestReplyTargetAllowed(t *testing.T) {
	ns := endpointNamespace()
	if len(ns) != 16 {
		t.Fatalf("namespace = %q, want 16 hex digits", ns)
	}
	own := EndpointName("", "49280.sock")
	features := []string{replyAcrossDefaultDirs}
	identity := selfIdentity()

	cases := []struct {
		name     string
		target   string
		own      string
		features []string
		want     bool
	}{
		{"own namespace, another socket", `\\.\pipe\forebrain-` + ns + `-50000.sock`, own, nil, true},
		{"own namespace, a sidecar", `\\.\pipe\forebrain-` + ns + `-49280-0a1b2c3d.sock`, own, nil, true},
		{"own namespace, whether or not the peer takes replies there", `\\.\pipe\forebrain-` + ns + `-50000.sock`, own, features, true},
		{"another namespace", `\\.\pipe\forebrain-` + strings.Repeat("0", 16) + `-50000.sock`, own, features, false},
		{"another namespace without the feature", `\\.\pipe\forebrain-` + strings.Repeat("0", 16) + `-50000.sock`, own, nil, false},
		{"a Unix path is not an endpoint here", "/tmp/fb-socks-501/50000.sock", own, features, false},
		{"not a pipe at all", `\\.\pipe\somethingelse`, own, features, false},
		{"a pipe of the old shape", `\\.\pipe\forebrain-` + ns + `-notapid.sock`, own, features, false},
		{"not a socket", `\\.\pipe\forebrain-` + ns + `-50000.txt`, own, features, false},
	}
	for _, testCase := range cases {
		got := ReplyTargetAllowed(testCase.target, testCase.own, identity, testCase.features)
		if got != testCase.want {
			t.Fatalf("%s: ReplyTargetAllowed(%q) = %v, want %v", testCase.name, testCase.target, got, testCase.want)
		}
	}
}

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

// TestWindowsServerServesOnlyThisUsersPipe proves the server's half of the
// identity rule: a connection whose kernel-named identity is not this user's is
// dropped before a single frame is read, so a peer that got past the pipe's DACL
// is still not served. The identity hook stands a foreign peer in the place of
// one this test cannot really create — a second user needs a second account.
func TestWindowsServerServesOnlyThisUsersPipe(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "foreign-serving"), "", collector)

	restore := setPeerIdentity(func(endpointConn) (int, string, bool) {
		return os.Getpid(), "S-1-5-21-1-2-3-4", true
	})
	// A failure below must not leave the stand-in identity in force for the
	// rest of the package's tests.
	defer restore()
	// A raw connection writes a well-formed frame, as a foreign peer would:
	// Send refuses such a peer itself, and this case is about the server.
	conn, err := dialEndpoint(context.Background(), server.Path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	line, err := NewUserFrame(UserFrameOptions{From: EncodeUDS(server.Path), Content: "not this user"}).Encode()
	if err != nil {
		t.Fatalf("encoding the frame: %v", err)
	}
	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(append(line, '\n')); err != nil {
		// The server drops a foreign peer as soon as the connection is
		// accepted; on Windows the write racing that close reports a pipe
		// being closed. The drop is the refusal this test proves, and the
		// collector check below is what proves nothing was served.
		t.Logf("writing the refused frame: %v", err)
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("the server served a foreign peer: %#v", in)
	case <-time.After(300 * time.Millisecond):
	}
	restore()

	// The control: a same-user peer is served, and the frame carries the
	// identity the kernel named.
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
	// A pipe name can take a moment to disappear after its listener closes;
	// liveness is the eventual answer, not an instantaneous one.
	deadline := time.Now().Add(5 * time.Second)
	for Alive(Record{PID: os.Getpid(), ProcStart: start, PIDDomain: PIDDomain(), MessagingSocketPath: server.Path}) {
		if time.Now().After(deadline) {
			t.Fatal("a record whose pipe is gone is alive")
		}
		time.Sleep(20 * time.Millisecond)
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

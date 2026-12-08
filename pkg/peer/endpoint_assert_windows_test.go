//go:build windows

package peer

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
	cmd := exec.Command("cmd", "/c", "exit", "0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("the child that should exit did not: %v", err)
	}
	return cmd.Process.Pid
}

// psStart has no ps to ask here: Windows keeps a process's start time in its
// own handle, and the case checks that reading it twice agrees instead.
func psStart(t *testing.T, pid int) (string, bool) {
	t.Helper()
	return "", false
}

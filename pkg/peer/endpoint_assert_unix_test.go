//go:build darwin || linux

package peer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The endpoint assertions the Listen tests share, in the shape they take where
// an endpoint is a file in a directory, plus the process facts the liveness
// tests read from `ps`.

// assertEndpointListens proves something is listening on name: a socket file
// only this user can open.
func assertEndpointListens(t *testing.T, name string) {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("%s is not a socket after listening", name)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, want 0600", info.Mode().Perm())
	}
}

// endpointBaseName is the part of an endpoint name a sidecar keeps.
func endpointBaseName(name string) string { return filepath.Base(name) }

// endpointContainer is what an endpoint name must not leave when a sidecar is
// chosen for it: its directory.
func endpointContainer(name string) string { return filepath.Dir(name) }

// leaveStaleEndpoint leaves behind what a process that is gone leaves behind:
// a socket file nobody listens on.
func leaveStaleEndpoint(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(name, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// requireEndpointDirectory skips a case that is about vetting a directory,
// which only exists where endpoints are files.
func requireEndpointDirectory(t *testing.T) { t.Helper() }

// requireShortNamespaceFallback skips a case that is about the 103-byte socket
// address limit and the /tmp namespace beside it, neither of which exists where
// an endpoint is a pipe.
func requireShortNamespaceFallback(t *testing.T) { t.Helper() }

// assertKeyFileOwnerOnly is the promise a key file makes: this user alone may
// read it. Here that is the file mode.
func assertKeyFileOwnerOnly(t *testing.T, path string, info os.FileInfo) {
	t.Helper()
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode = %v, want 0600", path, info.Mode().Perm())
	}
}

// assertRecordReadable is the promise a record makes: anyone may read it, which
// is what Claude Code does too, and here that is the file mode.
func assertRecordReadable(t *testing.T, info os.FileInfo) {
	t.Helper()
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("record mode = %v, want 0644", info.Mode().Perm())
	}
}

// makeSymlink leaves the link the "a receipt never follows one" case sends to.
func makeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
}

// deadPID runs a short-lived child and returns the pid once it has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("sleep 0: %v", err)
	}
	return cmd.Process.Pid
}

// psStart is what Claude Code itself would record for pid: the trimmed output
// of `LC_ALL=C TZ=UTC ps -o lstart= -p <pid>`. ps appears in this test only, to
// prove the in-process reading agrees with it byte for byte; the production
// code never runs a command. Where there is no ps to ask, the answer says so.
func psStart(t *testing.T, pid int) (string, bool) {
	t.Helper()
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ps -p %d: %v", pid, err)
	}
	return strings.TrimSpace(string(out)), true
}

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

// Where an endpoint is a file, a reply stays inside our own socket directory,
// or reaches one of the default directories of the same user — and only when the
// peer said it takes replies there.

func TestReplyTargetAllowed(t *testing.T) {
	const own = "/tmp/cc-socks/49280.sock"
	features := []string{replyAcrossDefaultDirs}
	identity := "501"

	cases := []struct {
		name     string
		target   string
		own      string
		features []string
		identity string
		want     bool
	}{
		{"same directory", "/tmp/cc-socks/50000.sock", own, nil, identity, true},
		{"same directory sidecar", "/tmp/cc-socks/49280-0a1b2c3d.sock", own, nil, identity, true},
		{"cc-socks default dir", "/tmp/cc-socks/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, true},
		{"cc-socks per-user dir", "/private/tmp/cc-socks-501/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, true},
		{"cc-socks wrong uid", "/tmp/cc-socks-777/50000.sock", "/run/user/501/cc-socks/1.sock", features, identity, false},
		{"fb-socks per-user dir", "/tmp/fb-socks-501/50000.sock", own, features, identity, true},
		{"fb-socks xdg dir", "/run/user/501/fb-socks/50000.sock", own, features, identity, true},
		{"fb-socks wrong uid", "/run/user/777/fb-socks/50000.sock", own, features, identity, false},
		{"unknown directory", "/tmp/elsewhere/50000.sock", own, features, identity, false},
		{"default dir without the feature", "/tmp/cc-socks-501/50000.sock", own, nil, identity, false},
		{"not a socket", "/tmp/cc-socks/50000.txt", own, features, identity, false},
		{"bad socket name in a default directory", "/tmp/cc-socks-501/notapid.sock", own, features, identity, false},
		{"an identity that is not a uid", "/tmp/cc-socks-501/50000.sock", own, features, "S-1-5-21-1", false},
	}
	for _, testCase := range cases {
		got := ReplyTargetAllowed(testCase.target, testCase.own, testCase.identity, testCase.features)
		if got != testCase.want {
			t.Fatalf("%s: ReplyTargetAllowed(%q) = %v, want %v", testCase.name, testCase.target, got, testCase.want)
		}
	}
}

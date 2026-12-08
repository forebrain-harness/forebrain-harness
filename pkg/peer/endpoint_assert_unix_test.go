//go:build darwin || linux

package peer

import (
	"os"
	"path/filepath"
	"testing"
)

// The endpoint assertions the Listen tests share, in the shape they take where
// an endpoint is a file in a directory.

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

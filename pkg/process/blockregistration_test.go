package process

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
)

// blockRegistration makes every registration attempt fail, and returns the
// path that blocks it so a test can clear it.
//
// Where an endpoint is a file in a directory, a regular file where that
// directory belongs stops the attempt: the directory cannot be created
// under it. Where an endpoint is a named pipe there is no such directory,
// so the attempt is stopped where it writes its own record instead: a
// directory where that record belongs cannot be written over.
//
// Either way the attempt fails before anything is registered, and the loop
// retries it on its next beat.
func blockRegistration(t *testing.T, env *peerTestEnv) string {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocker, []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	if peer.EndpointHasDirectory() {
		// The socket directory is what the attempt cannot create.
		t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", filepath.Join(blocker, "sock"))
		return blocker
	}
	// There is no socket directory here, so the rendezvous directory is
	// where the record goes, and a directory where that record belongs
	// cannot be written over.
	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getpid()))
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	return record
}

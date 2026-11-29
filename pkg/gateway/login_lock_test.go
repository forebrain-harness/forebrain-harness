package gateway

import (
	"errors"
	"path/filepath"
	"testing"
)

// TestLoginLockIsHeldAcrossOwners pins the cross-process half of the one-login
// rule: the loopback ports 1455/1457 are fixed resources, so a second owner of
// the same home is refused until the first lets go — even though it is another
// process and the in-process map knows nothing about it.
func TestLoginLockIsHeldAcrossOwners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "login.lock")
	first, err := acquireLoginLock(path)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer first.release()

	if _, err := acquireLoginLock(path); !errors.Is(err, errLoginLockHeld) {
		t.Fatalf("second acquire err = %v, want errLoginLockHeld", err)
	}

	first.release()
	second, err := acquireLoginLock(path)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	second.release()
}

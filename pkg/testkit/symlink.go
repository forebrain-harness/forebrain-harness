package testkit

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
)

// SymlinkOrSkip creates a symlink for a test. A machine that cannot make one
// — Windows without the Create Symbolic Link privilege (Developer Mode or an
// elevated account grants it), a sandbox that refuses the syscall — cannot
// exercise a test whose subject is symlink handling, so the test skips there.
// Any other failure is a broken fixture and fails the test.
func SymlinkOrSkip(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if symlinkUnsupported(err) {
			t.Skipf("symlinks unavailable on this machine: %v", err)
		}
		t.Fatalf("symlink %s -> %s: %v", newname, oldname, err)
	}
}

// symlinkUnsupported reports whether err is the platform refusing to create a
// symlink rather than the test naming a bad path.
func symlinkUnsupported(err error) bool {
	if runtime.GOOS == "windows" {
		// Windows answers with ERROR_PRIVILEGE_NOT_HELD (1314) without
		// Developer Mode; every creation failure there has that cause in
		// practice, and the alternative is a test that cannot run.
		return true
	}
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EOPNOTSUPP)
}

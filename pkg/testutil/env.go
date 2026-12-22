package testutil

import (
	"os"
	"testing"
)

// SetUserHome points the process's notion of the user's home directory at dir
// for the duration of the test.
//
// HOME is what Unix reads; Windows reads USERPROFILE. A test that sets only
// HOME leaves os.UserHomeDir answering the real profile there, so discovery
// walks the developer's own ~/.claude and ~/.agents skills (and anything else
// a real home holds) instead of the fixture. Setting both keeps the fixture
// isolated on every platform while leaving the production lookup untouched.
func SetUserHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// SetTempDir points every environment variable the standard library consults
// for a temp directory at dir. os.TempDir reads TMPDIR on Unix but TMP and
// TEMP on Windows, so a test that sets only TMPDIR keeps the real process temp
// root on Windows.
func SetTempDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

// UnsetEnv removes name for the duration of the test, restoring whatever the
// process had afterwards. os.Unsetenv alone is not restored by t.Cleanup, and
// a test that leaves an empty (not absent) variable behind changes a lookup
// that treats present-but-empty as set.
func UnsetEnv(t *testing.T, name string) {
	t.Helper()
	prev, ok := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(name, prev)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

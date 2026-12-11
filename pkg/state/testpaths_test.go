package state

import (
	"path/filepath"
	"runtime"
)

// testAbsPath is an absolute path a test may name as the file it read.
//
// The store refuses a relative path, and "/repo/app/notes.txt" is absolute
// only where a path starts with a slash. On Windows it names a path relative
// to the current drive, so the test names the same file the way the platform
// spells an absolute path.
func testAbsPath(parts ...string) string {
	if runtime.GOOS == "windows" {
		parts = append([]string{"C:\\repo"}, parts...)
	} else {
		parts = append([]string{"/repo"}, parts...)
	}
	return filepath.Join(parts...)
}

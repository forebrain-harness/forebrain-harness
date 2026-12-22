package testkit

import (
	"path/filepath"
	"testing"
)

// RealPath is the spelling the filesystem reports for path: symlinks resolved
// and, on Windows, an 8.3 short name expanded to the long one. The product
// anchors a skill, a trusted project or a rule at that spelling, while
// t.TempDir hands back whichever spelling TEMP carries — a shell or a service
// may spell the profile the short way (C:\Users\AB~1\…), and the two texts
// then name one directory without comparing equal. An assertion that needs
// the path the product prints compares against this, not against the temp
// directory's own text.
func RealPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return real
}

package testkit

import (
	"os"
	"path/filepath"
	"testing"
)

// A path spelled with "..", or through a symlink, resolves to the one spelling
// the filesystem reports — the spelling an assertion compares against.
func TestRealPathIsTheFilesystemsSpelling(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "SKILL.md")
	if err := os.WriteFile(file, []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}

	want := RealPath(t, file)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("the resolved path must exist: %v", err)
	}
	if got := RealPath(t, filepath.Join(dir, "target", "..", "target", "SKILL.md")); got != want {
		t.Fatalf("RealPath through .. = %q, want %q", got, want)
	}

	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable on this machine: %v", err)
	}
	if got := RealPath(t, filepath.Join(link, "SKILL.md")); got != want {
		t.Fatalf("RealPath through a symlink = %q, want %q", got, want)
	}
}

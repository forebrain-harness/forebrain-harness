//go:build windows

package process

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One directory has many spellings on Windows, and the peer guards have to read
// them as one place: a record written with a differently-cased cwd is still the
// same work tree, and a ledger line under it still prints a project path.

func TestSameWorkTreeIgnoresCaseOnWindows(t *testing.T) {
	root := resolvePath(t.TempDir())
	inside := filepath.Join(root, "pkg", "deep")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	shouted := strings.ToUpper(root)
	if shouted == root {
		t.Skip("this temporary directory has no letters to change case")
	}

	if !sameWorkTree(root, shouted) {
		t.Fatalf("sameWorkTree(%q, %q) = false, want true: one directory, two spellings", root, shouted)
	}
	if !sameWorkTree(inside, shouted) {
		t.Fatalf("sameWorkTree(%q, %q) = false, want true", inside, shouted)
	}
	if !pathUnderRoot(root, strings.ToUpper(inside)) {
		t.Fatalf("pathUnderRoot(%q, upper %q) = false, want true", root, inside)
	}
	if pathsEqual(root, filepath.Join(root, "other")) {
		t.Fatalf("pathsEqual said %q and a different directory are one place", root)
	}
}

// The ledger prints a path relative to the root, whatever case the write was
// recorded with: a ".." here would mean the guard read the tree as two.
func TestPeerTouchesRelativePathOnWindows(t *testing.T) {
	dir := touchLedger(t)
	f := startPeerOutbound(t, "cli-touch-case", nil)
	ctx := touchContext("cli-touch-case")
	root := f.env.LaunchDir
	file := filepath.Join(root, "Pkg", "Case.go")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	writeForeignTouch(t, dir, file, "cli-other-case", "elsewhere", now)

	got := f.port.TouchesBetween(ctx, root, now.Add(-time.Minute), now.Add(time.Minute))
	if len(got) != 1 {
		t.Fatalf("touches = %#v, want the other agent's write", got)
	}
	if strings.HasPrefix(got[0].Path, "..") || filepath.IsAbs(got[0].Path) {
		t.Fatalf("touch path = %q, want a path relative to the root", got[0].Path)
	}
	if !strings.EqualFold(got[0].Path, "Pkg/Case.go") {
		t.Fatalf("touch path = %q, want Pkg/Case.go", got[0].Path)
	}
}

// relativeToRoot must not answer with ".." for a path inside the root spelled
// in another case — that is the symptom the case-insensitive comparison exists
// to prevent.
func TestRelativeToRootOnWindows(t *testing.T) {
	root := resolvePath(t.TempDir())
	inside := filepath.Join(root, "cmd", "tool", "main.go")
	if rel := relativeToRoot(root, inside); rel != "cmd/tool/main.go" {
		t.Fatalf("relativeToRoot = %q, want cmd/tool/main.go", rel)
	}
	if !pathsEqual(strings.ToUpper(root), root) {
		t.Fatalf("pathsEqual(%q, %q) = false", strings.ToUpper(root), root)
	}
}

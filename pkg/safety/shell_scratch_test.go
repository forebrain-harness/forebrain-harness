package safety

import (
	"os"
	"path/filepath"
	"testing"
)

// The subshell counts are what let the classifier track a clause's directory
// across a ")", and a substitution's own parentheses are not one of them:
// "$(cd /tmp)" is a value the clause expands, not a subshell the clause is
// inside.
func TestSplitShellClassifyClausesSubshellCounts(t *testing.T) {
	cases := []struct {
		cmd         string
		open, close int
	}{
		{"(cd /tmp) && echo hi > x", 1, 1},
		{"(cd /tmp && echo hi > x)", 1, 1},
		{"{ ls; }", 1, 1},
		{"echo $(cd /tmp) > /tmp/x", 0, 0},
		{"echo $((1+2)) > /tmp/x", 0, 0},
		{"echo hi > /tmp/x", 0, 0},
	}
	for _, tt := range cases {
		clauses, _, _ := splitShellClassifyClauses(tt.cmd)
		open, closing := 0, 0
		for _, clause := range clauses {
			open += clause.SubshellOpen
			closing += clause.SubshellClose
		}
		if open != tt.open || closing != tt.close {
			t.Fatalf("%q = %d open, %d close; want %d, %d", tt.cmd, open, closing, tt.open, tt.close)
		}
	}
}

// The classifier admits a command from the read-only table with unrestricted
// operands, which is only sound while every name in that table writes nothing
// whatever its arguments. A name the classifier dispatches by argument (find,
// git, sed, sort...) is not one of those, and adding it to the table would let a
// write through as read-only - so this pins the invariant.
func TestShellReadOnlyTableAdmitsNoArgumentAwareCommand(t *testing.T) {
	t.Setenv("CDPATH", "")
	args := []string{"-delete", "-i", "-o", "*"}
	for name := range shellReadOnlyCommands {
		if got := classifyCommand(name, args, nil, ""); got != ShellMutationReadOnly {
			t.Fatalf("%q is in the read-only table but classifies as %s with %v - it would be admitted unread", name, got, args)
		}
	}
}

// ShellScratchRoots is the one definition of "the disposable regions": the
// sandbox's temp policy and the classifier's readable roots must not describe
// them twice.
func TestShellScratchRootsIsTheTempPair(t *testing.T) {
	roots := ShellScratchRoots()
	if len(roots) == 0 {
		t.Fatal("ShellScratchRoots returned nothing")
	}
	if filepath.Separator == '/' && len(roots) < 2 {
		t.Fatalf("ShellScratchRoots = %v, want $TMPDIR and /tmp", roots)
	}
	seen := map[string]struct{}{}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			t.Fatalf("scratch root %q is not absolute", root)
		}
		if _, dup := seen[root]; dup {
			t.Fatalf("scratch root %q is listed twice: %v", root, roots)
		}
		seen[root] = struct{}{}
		if info, err := os.Stat(root); err == nil && !info.IsDir() {
			t.Fatalf("scratch root %q is not a directory", root)
		}
	}
}

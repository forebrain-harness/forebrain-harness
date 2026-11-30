package safety

import (
	"os"
	"path/filepath"
	"strings"
)

// Plan-mode scratch: the disposable regions a session may write.
//
// Two things live here, both shared with the rest of the classifier: the OS
// regions that count as disposable scratch, and the command names that write
// files there. Plan mode itself has no shell gate and no scratch proof - the
// shell runs under the session's ordinary sandbox and approval policy, and the
// model keeps the project unchanged by instruction (owner ruling 2026-11-30).
// The regions survive because the workspace-write sandbox grants them by
// definition and the classifier reads them as readable roots, which is an
// allowance rather than a gate.

// ShellScratchRoots returns the OS regions a workspace-write sandbox may write:
// its own temp directory and, on the platforms that have one, /tmp. The
// workspace-write sandbox already grants this pair by definition (plan 206), so
// the seams that need the list read one definition rather than several
// descriptions of the same idea.
func ShellScratchRoots() []string {
	roots := make([]string, 0, 2)
	if dir := strings.TrimSpace(os.TempDir()); dir != "" {
		roots = append(roots, filepath.Clean(dir))
	}
	if filepath.Separator == '/' {
		// Mirrors FileSystemSpecialPathSlashTmp.Resolve: the path exists and it
		// is a directory, or there is no such region on this host.
		if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
			roots = append(roots, "/tmp")
		}
	}
	seen := make(map[string]struct{}, len(roots))
	out := roots[:0]
	for _, root := range roots {
		if _, dup := seen[root]; dup {
			continue
		}
		seen[root] = struct{}{}
		out = append(out, root)
	}
	return out
}

// shellScratchLiteralTarget reports whether a written path is the path in the
// text rather than the result of an expansion: no variables, command
// substitution, globbing or brace expansion. A path this returns false for is one
// nothing can place, so none of them may reach a comparison against a region.
// eval reads its operand through this same test: the characters that make a path
// unreadable are the ones that make a script unreadable.
func shellScratchLiteralTarget(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	return !strings.ContainsAny(path, "$`~*?[{")
}

// shellScratchReadOnlyCommand reports whether the classifier's read-only table
// proves this name writes nothing, whatever its operands.
func shellScratchReadOnlyCommand(name string) bool {
	_, ok := shellReadOnlyCommands[name]
	return ok
}

// shellScratchCommands is the one set of command names that write files, used by
// the classifier where it has to tell a data clause from one that runs. A name
// absent from it is not treated as a writer.
var shellScratchCommands = map[string]struct{}{
	"rm": {}, "rmdir": {}, "mkdir": {}, "touch": {}, "unlink": {}, "shred": {},
	"truncate": {}, "ln": {}, "mv": {}, "cp": {}, "install": {}, "dd": {},
	"tee": {}, "chmod": {}, "chown": {}, "chgrp": {}, "curl": {}, "wget": {},
	"unzip": {}, "tar": {},
}

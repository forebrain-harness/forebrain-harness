package process

import (
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
)

// requireClaudeCode skips a case whose subject is Claude Code interop.
//
// Interop is off on Windows until a spike has established what local
// transport Claude Code's Windows build speaks (owner ruling 2026-12-08),
// so a process there never enters CC mode: no CC record appears and the
// detection helper answers false even for a directory that exists. A case
// about that mode has nothing to observe on such a platform.
func requireClaudeCode(t *testing.T) {
	t.Helper()
	if !peer.ClaudeCodeSupported() {
		t.Skip("Claude Code interop is unavailable on this platform")
	}
}

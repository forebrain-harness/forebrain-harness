package gateway

import (
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
)

// TestSessionSandboxModesAreExactlyTheThreeCodexModes pins the composer's
// vocabulary to the server's own config.SandboxMode set — no fourth value, no
// spelling drift from the /sandbox semantics.
func TestSessionSandboxModesAreExactlyTheThreeCodexModes(t *testing.T) {
	modes := sessionSandboxModes()
	want := []string{
		string(config.SandboxModeReadOnly),
		string(config.SandboxModeWorkspaceWrite),
		string(config.SandboxModeDangerFullAccess),
	}
	if len(modes) != len(want) {
		t.Fatalf("modes = %v, want %v", modes, want)
	}
	for i := range want {
		if modes[i] != want[i] {
			t.Fatalf("modes[%d] = %q, want %q", i, modes[i], want[i])
		}
		if !validSessionSandboxMode(modes[i]) {
			t.Fatalf("%q must be accepted", modes[i])
		}
	}
	for _, bad := range []string{"", "read_only", "workspace-write ", "everything"} {
		if validSessionSandboxMode(bad) {
			t.Fatalf("%q must be refused", bad)
		}
	}
}

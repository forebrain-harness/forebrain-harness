package migrate

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWorkBuddyRootAtPrefersOverrideAndEnv pins the root precedence the third
// source shares with Claude Code: an explicit directory wins, then the test
// override, then $WORKBUDDY_CONFIG_DIR, then ~/.workbuddy.
func TestWorkBuddyRootAtPrefersOverrideAndEnv(t *testing.T) {
	dir := t.TempDir()
	envHome := filepath.Join(dir, "env-home")
	overrideHome := filepath.Join(dir, "override-home")
	explicitHome := filepath.Join(dir, "explicit-home")
	for _, path := range []string{envHome, overrideHome, explicitHome} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("WORKBUDDY_CONFIG_DIR", envHome)
	previous := workbuddyRootOverride
	workbuddyRootOverride = ""
	t.Cleanup(func() { workbuddyRootOverride = previous })

	if got := workbuddyRootAt(""); got != envHome {
		t.Fatalf("env root = %q want %q", got, envHome)
	}
	workbuddyRootOverride = overrideHome
	if got := workbuddyRootAt(""); got != overrideHome {
		t.Fatalf("override root = %q want %q", got, overrideHome)
	}
	if got := workbuddyRootAt(explicitHome); got != explicitHome {
		t.Fatalf("explicit root = %q want %q", got, explicitHome)
	}
	// A directory that does not exist is not a source home, whichever way it
	// was named.
	if got := workbuddyRootAt(filepath.Join(dir, "nope")); got != "" {
		t.Fatalf("missing explicit root = %q", got)
	}
	workbuddyRootOverride = ""
	t.Setenv("WORKBUDDY_CONFIG_DIR", filepath.Join(dir, "missing"))
	if got := workbuddyRootAt(""); got != "" {
		t.Fatalf("missing env root = %q", got)
	}
}

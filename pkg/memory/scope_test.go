package memory

import (
	"path/filepath"
	"testing"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// TestProjectScopeRejectsKeysThatEscapeTheScopeDir pins that a project scope
// key names exactly one directory segment: a dot segment, a path separator or
// a NUL byte would let the scope folder escape memories/projects to the
// memories folder, the agent workspace root or a parent of it.
func TestProjectScopeRejectsKeysThatEscapeTheScopeDir(t *testing.T) {
	for _, key := range []string{
		"",
		"   ",
		".",
		"..",
		"../..",
		"../../..",
		"../a",
		"a/..",
		"a/b",
		`a\b`,
		`..\..`,
		"a\x00b",
	} {
		if scope, ok := ProjectScope(key); ok {
			t.Fatalf("ProjectScope(%q) = %+v, want refusal: the key is not a single path segment", key, scope)
		}
	}
}

// TestProjectScopeAcceptsDerivedProjectKeys pins that the keys the runtime
// actually mints (state.ProjectKeyForRoot) still resolve: the containment rule
// must add no false refusal, so a key starting with a dash, holding a dot or
// non-ASCII characters keeps working.
func TestProjectScopeAcceptsDerivedProjectKeys(t *testing.T) {
	for _, root := range []string{
		"/home/ada/work/openclaw",
		"/tmp/mine",
		`C:\Users\ada\work\app`,
		"/home/ada/工作区/项目",
		t.TempDir(),
	} {
		key := state.ProjectKeyForRoot(root)
		if key == "" {
			t.Fatalf("ProjectKeyForRoot(%q) returned an empty key", root)
		}
		scope, ok := ProjectScope(key)
		if !ok {
			t.Fatalf("ProjectScope(%q) refused the key derived from %q", key, root)
		}
		if scope.Kind != ScopeProject || scope.Key != key {
			t.Fatalf("ProjectScope(%q) = %+v, want a project scope carrying the key", key, scope)
		}
	}
	for _, key := range []string{"-Users-doudou-workspace-app", "-Test-memfiles", "k", "a.b"} {
		if _, ok := ProjectScope(key); !ok {
			t.Fatalf("ProjectScope(%q) refused a single-segment key", key)
		}
	}
}

// TestProjectScopeRootsStayUnderTheProjectSegment pins where an accepted scope
// resolves: one directory under <workspace>/memories/projects/ and one under
// <workspace>/state/memories/, never the workspace root or a parent of it.
func TestProjectScopeRootsStayUnderTheProjectSegment(t *testing.T) {
	workspace := t.TempDir()
	roots, err := ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	projectsDir := filepath.Join(workspace, MemoryDirName, "projects")
	for _, root := range []string{"/home/ada/work/openclaw", "/tmp/mine", `C:\Users\ada\app`, "/home/ada/工作区/项目"} {
		key := state.ProjectKeyForRoot(root)
		scope, ok := ProjectScope(key)
		if !ok {
			t.Fatalf("ProjectScope(%q) refused the key derived from %q", key, root)
		}
		resolved := roots.Scope(scope)
		if filepath.Clean(resolved.MemoryRoot) != filepath.Join(projectsDir, key) {
			t.Fatalf("MemoryRoot(%q) = %q, want it directly under %q", key, resolved.MemoryRoot, projectsDir)
		}
		rel, err := filepath.Rel(projectsDir, resolved.MemoryRoot)
		if err != nil || rel != key {
			t.Fatalf("MemoryRoot(%q) = %q is not the single segment %q under %q (rel=%q err=%v)", key, resolved.MemoryRoot, key, projectsDir, rel, err)
		}
		wantState := filepath.Join(workspace, "state", "memories", key)
		if filepath.Clean(resolved.stateScopeRoot()) != wantState {
			t.Fatalf("state scope root(%q) = %q, want %q", key, resolved.stateScopeRoot(), wantState)
		}
	}
}

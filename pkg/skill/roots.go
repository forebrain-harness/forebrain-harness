package skill

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

// projectSkillDirs are the project-scoped skill directories forebrain honors,
// highest priority first: its own, then the tool-neutral .agents convention,
// then the two agent-specific directories a repository is most likely to
// already carry. A team that has committed skills for Claude Code or Codex has
// committed skills for this repository, and making the user copy them into
// .forebrain/skills to use them here would just create a second copy to keep in
// sync.
//
// All of them are gated on the same trust check: every one is instructions —
// and often scripts — that arrive with a checkout.
var projectSkillDirs = [][]string{
	{".forebrain", "skills"},
	{".agents", "skills"},
	{".claude", "skills"},
	{".codex", "skills"},
}

// userSkillDirs are the cross-tool user-level skill directories, relative to
// the OS user home. They are the personal counterparts of the project dirs: a
// skill library the user already installed for another agent works here too.
//
// Unlike the project dirs these are shared across agents: they are a layer
// of their own (skillLayers, OriginCrossTool) and are scanned with the rest,
// so a skill installed for another agent's tool names loads here too. They
// rank below $FOREBRAIN_HOME/skills and above the built-in .system layer,
// which is what keeps a same-named personal skill in charge. Either default
// can be overridden per skill from /skills.
var userSkillDirs = [][]string{
	{".agents", "skills"},
	{".claude", "skills"},
	{".codex", "skills"},
}

// AgentSkillRoots returns the skill roots one runtime sees, highest priority
// first. The trusted project roots come from the launch context, which the
// caller froze when the runtime was built — a gateway serves sessions in
// several projects, so the project a session's skills belong to is session
// state, never something this package may re-derive from the process working
// directory. The launch trust prompt is the gate, and it runs for every
// directory — version controlled or not — so a trusted plain directory gets
// the same project skills a trusted checkout gets.
func AgentSkillRoots(home string, workspaceRoot string, launch safety.ProjectContext) []string {
	var trusted []string
	if launch.IsTrusted() {
		if root := strings.TrimSpace(launch.Project.Root); root != "" {
			trusted = projectSkillRootsForRoot(root)
		}
	}
	return agentSkillRoots(home, workspaceRoot, trusted)
}

func agentSkillRoots(home string, workspaceRoot string, trustedProjectRoots []string) []string {
	return RootPaths(skillLayers(home, workspaceRoot, trustedProjectRoots))
}

// UserSkillRoots returns the cross-tool user-level skill roots, highest
// priority first. Empty when the OS user home cannot be resolved.
func UserSkillRoots() []string {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	userHome = strings.TrimSpace(userHome)
	if userHome == "" {
		return nil
	}
	out := make([]string, 0, len(userSkillDirs))
	for _, parts := range userSkillDirs {
		segments := append([]string{userHome}, parts...)
		out = append(out, filepath.Clean(filepath.Join(segments...)))
	}
	return out
}

// TrustedProjectSkillRoots returns the project skill roots that may reach the
// model: empty unless projectRoot sits in a project the user has trusted.
// The launch trust prompt is the whole gate — it runs for every directory, version
// controlled or not — so a plain directory the user created themselves gets
// the same project skills a trusted checkout gets, and a directory nobody has
// judged gets none. The project root is treated as the exact boundary: callers
// pass an already-resolved root (a launch project's git root, or a root the
// user registered as a project), and resolving a registered subdirectory up
// to an enclosing checkout would relocate the project onto the checkout.
func TrustedProjectSkillRoots(home string, projectRoot string) []string {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return nil
	}
	root := CanonicalSkillPath(projectRoot)
	if root == "" {
		root = projectRoot
	}
	trusted, err := safety.IsTrusted(strings.TrimSpace(home), safety.Project{Root: root})
	if err != nil || !trusted {
		return nil
	}
	return projectSkillRootsForRoot(root)
}

// ProjectSkillRootsForDir returns the project skill roots for a project root
// treated as the exact boundary, with no trust check. It answers "which
// directories does this project hold", which is what naming and
// classification need; anything that decides what the model may load must use
// TrustedProjectSkillRoots instead. The directory is required: a skill root
// that depends on where the process happens to run is the bug this package
// exists to avoid.
func ProjectSkillRootsForDir(dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	return projectSkillRootsForRoot(CanonicalSkillPath(dir))
}

func projectSkillRootsForRoot(projectRoot string) []string {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return nil
	}
	out := make([]string, 0, len(projectSkillDirs))
	for _, parts := range projectSkillDirs {
		segments := append([]string{projectRoot}, parts...)
		out = append(out, filepath.Clean(filepath.Join(segments...)))
	}
	return out
}

// CanonicalSkillPath is the one spelling of a skill directory used as a key.
// Absolute, symlink-resolved, and cleaned: the skill runtime, the toggle store,
// and the /skills picker all normalize through this, so a skill reached by two
// different paths (a symlinked workspace, a relative root) is still one skill
// with one enabled flag and one load mode.
//
// The answer is memoised. Resolving a path costs one file query per component,
// and a session load asks for the same handful of directories hundreds of times
// through the discovery, the version lookup, the toggle store and the picker —
// on Windows, where every query is a file-system round trip, that is seconds of
// a session's startup. The answer only changes when a symlink on disk changes,
// and a running session pins its skill paths when it loads them: a version
// publish copies the files, it does not re-point a symlink under a session that
// is already running.
func CanonicalSkillPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if cached, ok := canonicalPathCache.load(path); ok {
		return cached
	}
	resolved := resolveCanonicalSkillPath(path)
	canonicalPathCache.store(path, resolved)
	return resolved
}

// resolveCanonicalSkillPath is CanonicalSkillPath without the memo.
func resolveCanonicalSkillPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	// Resolve the deepest ancestor that exists and re-attach the gateway. Doing it
	// this way keeps the answer stable for a path that does not exist yet — a
	// skill directory being classified before it is created, or a root built
	// from configuration — which a bare EvalSymlinks cannot do: it fails on the
	// whole path and leaves /var next to an already-resolved /private/var.
	remainder := ""
	for dir := path; ; {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil && strings.TrimSpace(resolved) != "" {
			return filepath.Clean(filepath.Join(resolved, remainder))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		remainder = filepath.Join(filepath.Base(dir), remainder)
		dir = parent
	}
}

// canonicalPathTable memoises resolved skill paths. It is bounded: a long
// lived process that keeps resolving new paths (a test run, a gateway serving
// many workspaces) drops the whole table rather than growing without end.
type canonicalPathTable struct {
	mu      sync.Mutex
	entries map[string]string
}

// canonicalPathCacheLimit is how many resolved paths are kept. A session load
// asks for a few dozen; the limit leaves room for many sessions and keeps the
// table small.
const canonicalPathCacheLimit = 4096

func (c *canonicalPathTable) load(path string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return "", false
	}
	v, ok := c.entries[path]
	return v, ok
}

func (c *canonicalPathTable) store(path, resolved string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= canonicalPathCacheLimit {
		c.entries = make(map[string]string, canonicalPathCacheLimit/4)
	}
	c.entries[path] = resolved
}

var canonicalPathCache = &canonicalPathTable{}

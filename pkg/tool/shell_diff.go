package tool

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// ShellEditDiff is the per-file diff of the working-tree changes one shell
// command made. It rides the completion output the surfaces render from and
// never reaches the model.
type ShellEditDiff struct {
	Files        []ShellEditDiffFile `json:"files"`
	MoreFiles    int                 `json:"more_files"`
	ChangedFiles []string            `json:"changed_files,omitempty"` // absolute, at most 200
	Unavailable  bool                `json:"unavailable,omitempty"`
	Skipped      bool                `json:"skipped,omitempty"`
	Shared       bool                `json:"shared,omitempty"`
	TreeMoved    bool                `json:"tree_moved,omitempty"`
}

type ShellEditDiffFile struct {
	Path        string `json:"path"`         // absolute
	DisplayPath string `json:"display_path"` // relative to the command's working directory when inside it
	Status      string `json:"status"`       // "created", "deleted" or "updated"
	Added       int    `json:"added"`
	Deleted     int    `json:"deleted"`
	UnifiedDiff string `json:"unified_diff,omitempty"`
}

// DecodeShellEditDiff normalizes the "shell_edit_diff" output value: the struct
// on a live step, its JSON map after a replay.
func DecodeShellEditDiff(v any) (ShellEditDiff, bool) {
	switch x := v.(type) {
	case nil:
		return ShellEditDiff{}, false
	case ShellEditDiff:
		return x, true
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ShellEditDiff{}, false
		}
		var out ShellEditDiff
		if err := json.Unmarshal(b, &out); err != nil {
			return ShellEditDiff{}, false
		}
		return out, true
	}
}

// HookToolResponse is the tool_response a PostToolUse hook receives (Claude
// Code's shape): for shell, the result object the model was given, decoded,
// plus the working-tree diff the command made; any other tool's result passes
// through unchanged.
func HookToolResponse(ctx context.Context, toolName string, out any) any {
	if toolName != "shell" {
		return out
	}
	encoded, ok := out.(string)
	if !ok {
		return out
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(encoded), &obj); err != nil {
		return out
	}
	if completion, ok := ToolCompletionFromContext(ctx); ok {
		if diff, ok := DecodeShellEditDiff(completion.Output["shell_edit_diff"]); ok {
			obj["shell_edit_diff"] = diff
		}
	}
	return obj
}

// The snapshot diff's knobs as constants; they stay vars so
// tests can shrink them.
var (
	shellDiffMaxFiles        = 5                      // files shown with hunks
	shellDiffMaxHunkLines    = 400                    // per file
	shellDiffMaxHunkChars    = 64000                  // per file
	shellDiffMaxChangedFiles = 200                    // changed_files cap (for hooks, plan 131)
	shellDiffMaxHashBytes    = int64(20_000_000)      // bigger files are tracked by size+mtime, never hashed
	shellDiffMaxBlobBytes    = int64(5_000_000)       // a side bigger than this is not read for a diff
	shellDiffMaxExamined     = 50                     // candidates read before the rest is only counted
	shellDiffFirstTimeout    = 10 * time.Second       // the first snapshot also builds the private repo
	shellDiffTimeout         = 750 * time.Millisecond // 2s on windows
	shellDiffGiveUpAfter     = 2                      // consecutive failures per repository per process
	shellDiffArgBatchBytes   = 28000
	shellDiffGit             = "git" // the executable; tests point it at a missing binary to inject failures
)

// The empty blob in both object formats: a file created or deleted with no
// bytes shows as a header line with no hunks.
const (
	shellDiffEmptyBlobSHA1   = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"
	shellDiffEmptyBlobSHA256 = "473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813"
)

var shellDiffHashRe = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

var shellDiffGitWorktreeName = regexp.MustCompile(`^git~\d+$`)

// shellDiffPathValid mirrors git's worktree path rules closely enough for
// snapshot purposes: no absolute paths, control characters (including the
// Unicode spaces git itself rejects), dot segments, or .git-lookalike names.
func shellDiffPathValid(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	if runtime.GOOS == "windows" && strings.Contains(p, ":") {
		return false
	}
	for _, ch := range p {
		if ch < 0x20 || ch == 0x7f || (ch >= 0x80 && ch <= 0x9f) || ch == 0xa0 || ch == 0x3000 {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		seg = strings.ToLower(strings.TrimRight(seg, ". "))
		if seg == ".git" || shellDiffGitWorktreeName.MatchString(seg) {
			return false
		}
	}
	return true
}

// shellDiffRepos is the process-level registry of repositories being watched,
// keyed by work tree root. The registry mutex also guards every repo.inflight
// map: a snapshot holds repo.mu for its whole duration, so inflight membership
// must not depend on it or a second concurrent command could only register
// after the first snapshot finished, and "shared" would be undetectable.
var shellDiffRepos = struct {
	sync.Mutex
	m map[string]*shellDiffRepo
}{m: map[string]*shellDiffRepo{}}

// shellSnapState is one snapshot's full state: the private tree hash, the
// signature map of the files too large to hash, and the rel paths skipped
// because a parent directory is a symlink. Snapshots are values, so a watch's
// before-state can never be mutated by a later snapshot on the same repo.
type shellSnapState struct {
	tree    string
	large   map[string]string // rel path -> "size mtimeUnixNano" (or "unreadable")
	symlink map[string]bool   // rel paths whose parent dirs are not all real
}

type shellDiffRepo struct {
	mu          sync.Mutex // serializes every git call against the private index
	top         string     // work tree root
	seedIndex   string     // <git-dir>/index — the user's index, copied once as the seed
	excludeFile string     // <git-common-dir>/info/exclude
	objects     string     // <git-common-dir>/objects; "" on a standalone repo
	sha256      bool
	standalone  bool   // a private repo over a non-git directory: no seed, no alternates
	private     string // private GIT_DIR; "" until set up
	lastSnap    shellSnapState
	failures    int
	inflight    map[*shellDiffToken]bool // value: true once the token has seen another run
}

// shellDiffScrubEnv returns os.Environ() without every GIT_* variable, so no
// ambient git configuration leaks into the private repository.
func shellDiffScrubEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func shellDiffDiscoveryEnv() []string {
	return append(shellDiffScrubEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}

// privateEnv is the environment every git call against the private repository
// runs with: isolated configuration, no system files, no filters, no prompts.
// Only status asks for optional locks, so it can refresh the private index's
// stat cache on its way through.
func (r *shellDiffRepo) privateEnv(status bool) []string {
	env := append(shellDiffScrubEnv(),
		"GIT_DIR="+r.private,
		"GIT_WORK_TREE="+r.top,
		"GIT_CONFIG_GLOBAL="+filepath.Join(r.private, "config.global"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	if status {
		env = append(env, "GIT_OPTIONAL_LOCKS=1")
	} else {
		env = append(env, "GIT_OPTIONAL_LOCKS=0")
	}
	return env
}

// shellDiffRun runs one git invocation with a hard timeout, stdout and stderr
// kept apart so a warning can never corrupt parsed output.
func shellDiffRun(ctx context.Context, env []string, timeout time.Duration, stdin []byte, args ...string) (string, error) {
	if timeout <= 0 {
		timeout = shellDiffTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, shellDiffGit, args...)
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cctx.Err() != nil {
		return "", cctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (r *shellDiffRepo) gitEnv(ctx context.Context, env []string, timeout time.Duration, stdin []byte, sub ...string) (string, error) {
	args := append([]string{
		"-C", r.top, "--literal-pathspecs",
		"-c", "core.quotePath=false", "-c", "core.safecrlf=false", "-c", "core.askPass=",
	}, sub...)
	return shellDiffRun(ctx, env, timeout, stdin, args...)
}

func (r *shellDiffRepo) git(ctx context.Context, timeout time.Duration, stdin []byte, sub ...string) (string, error) {
	return r.gitEnv(ctx, r.privateEnv(false), timeout, stdin, sub...)
}

func shellDiffWriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}

var shellDiffSweepOnce sync.Once

// shellDiffSweep removes private directories left behind by processes that
// died: anything not owned by this pid and untouched for a day.
func shellDiffSweep(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	prefix := fmt.Sprintf("%d-", os.Getpid())
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		os.RemoveAll(filepath.Join(base, e.Name()))
	}
}

func shellDiffHash12(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

func shellDiffRandHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

// shellDiffRepoFor discovers the git repository cwd sits in and returns this
// process's watcher for it, or nil when cwd is not a work tree (or the
// repository has already failed too often).
func shellDiffRepoFor(ctx context.Context, cwd string) *shellDiffRepo {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	out, err := shellDiffRun(ctx, shellDiffDiscoveryEnv(), 2*time.Second, nil,
		"-C", cwd, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--git-dir", "--git-common-dir", "--show-object-format")
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 {
		return nil
	}
	top := strings.TrimSpace(lines[0])
	gitDir := strings.TrimSpace(lines[1])
	commonDir := strings.TrimSpace(lines[2])
	objectFormat := strings.TrimSpace(lines[3])
	if top == "" || gitDir == "" || commonDir == "" {
		return nil
	}
	shellDiffRepos.Lock()
	defer shellDiffRepos.Unlock()
	r := shellDiffRepos.m[top]
	if r == nil {
		r = &shellDiffRepo{
			top:      top,
			objects:  filepath.Join(commonDir, "objects"),
			sha256:   objectFormat == "sha256",
			inflight: map[*shellDiffToken]bool{},
		}
		if fi, err := os.Stat(filepath.Join(gitDir, "index")); err == nil && fi.Size() <= 256<<20 {
			r.seedIndex = filepath.Join(gitDir, "index")
		}
		r.excludeFile = filepath.Join(commonDir, "info", "exclude")
		shellDiffRepos.m[top] = r
	}
	if r.failures >= shellDiffGiveUpAfter {
		return nil
	}
	return r
}

// setup builds the private GIT_DIR under the system temp directory: an
// alternates link to the user's object store (reads shared, writes private),
// every filter and hook neutralized, and the user's index copied in as the
// seed so the first diff is against the user's own baseline rather than an
// empty tree.
func (r *shellDiffRepo) setup(ctx context.Context, timeout time.Duration) error {
	base := filepath.Join(os.TempDir(), "forebrain-shell-diff")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	shellDiffSweepOnce.Do(func() { shellDiffSweep(base) })
	private := filepath.Join(base, fmt.Sprintf("%d-%s-%s", os.Getpid(), shellDiffHash12(r.top), shellDiffRandHex(4)))
	for _, dir := range []string{
		filepath.Join(private, "objects", "info"),
		filepath.Join(private, "refs", "heads"),
		filepath.Join(private, "info"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	r.private = private
	if err := shellDiffWriteFile(filepath.Join(private, "HEAD"), []byte("ref: refs/heads/main\n")); err != nil {
		return err
	}
	format := "0"
	if r.sha256 {
		format = "1"
	}
	config := "[core]\n\trepositoryformatversion = " + format + "\n\tbare = false\n\tlogallrefupdates = false\n\tuntrackedCache = true\n"
	if r.sha256 {
		config += "[extensions]\n\tobjectformat = sha256\n"
	}
	if err := shellDiffWriteFile(filepath.Join(private, "config"), []byte(config)); err != nil {
		return err
	}
	if r.objects != "" {
		if err := shellDiffWriteFile(filepath.Join(private, "objects", "info", "alternates"), []byte(r.objects+"\n")); err != nil {
			return err
		}
	}
	// No working-tree transformation may ever run on snapshot content.
	if err := shellDiffWriteFile(filepath.Join(private, "info", "attributes"), []byte("* -filter -working-tree-encoding -text -eol -ident !diff\n")); err != nil {
		return err
	}
	var exclude []byte
	if data, err := os.ReadFile(r.excludeFile); err == nil && len(data) <= 64<<10 {
		exclude = data
	}
	if err := shellDiffWriteFile(filepath.Join(private, "info", "exclude"), exclude); err != nil {
		return err
	}
	var global []byte
	if path, err := shellDiffRun(ctx, shellDiffDiscoveryEnv(), 750*time.Millisecond, nil,
		"config", "--global", "--get", "--path", "core.excludesFile"); err == nil {
		path = strings.TrimSpace(path)
		if path != "" && filepath.IsAbs(path) && !strings.ContainsAny(path, "\n\r\x00") {
			quoted := strings.ReplaceAll(path, `\`, `\\`)
			quoted = strings.ReplaceAll(quoted, `"`, `\"`)
			global = []byte("[core]\n\texcludesFile = \"" + quoted + "\"\n")
		}
	}
	if err := shellDiffWriteFile(filepath.Join(private, "config.global"), global); err != nil {
		return err
	}
	if r.seedIndex != "" {
		if data, err := os.ReadFile(r.seedIndex); err == nil {
			indexPath := filepath.Join(private, "index")
			if err := shellDiffWriteFile(indexPath, data); err == nil {
				if bad, err := r.seedIndexValid(ctx, timeout); err != nil || bad {
					os.Remove(indexPath)
				}
			}
		}
	}
	if _, err := r.git(ctx, timeout, nil, "update-index", "--untracked-cache"); err != nil {
		return err
	}
	treeOut, err := r.git(ctx, timeout, nil, "write-tree")
	if err != nil {
		return err
	}
	tree := strings.TrimSpace(treeOut)
	if !shellDiffHashRe.MatchString(tree) {
		return fmt.Errorf("shell diff: write-tree returned %q", tree)
	}
	if _, err := r.commitTree(ctx, timeout, tree); err != nil {
		return err
	}
	// Nil maps on purpose: the first snapshot after setup must run through
	// classifyChanged, so the unchanged fast-path (which needs a large map)
	// cannot fire on state no classification has filled in yet.
	r.lastSnap = shellSnapState{tree: tree}
	return nil
}

// seedIndexValid checks the copied index only holds plain stage-0 entries with
// usable paths; anything else restarts from an empty index.
func (r *shellDiffRepo) seedIndexValid(ctx context.Context, timeout time.Duration) (bool, error) {
	out, err := r.git(ctx, timeout, nil, "ls-files", "-z", "--stage")
	if err != nil {
		return false, err
	}
	for _, rec := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		tab := strings.IndexByte(rec, '\t')
		if tab < 0 {
			return false, nil
		}
		fields := strings.Fields(rec[:tab])
		if len(fields) < 3 || fields[len(fields)-1] != "0" {
			return false, nil
		}
		if !shellDiffPathValid(rec[tab+1:]) {
			return false, nil
		}
	}
	return true, nil
}

// commitTree pins a snapshot tree on the private refs/heads/main with fixed
// authorship, so nothing here ever depends on (or writes) the user's config.
func (r *shellDiffRepo) commitTree(ctx context.Context, timeout time.Duration, tree string) (string, error) {
	env := append(r.privateEnv(false),
		"GIT_AUTHOR_NAME=forebrain-shell-diff",
		"GIT_AUTHOR_EMAIL=forebrain-shell-diff@localhost",
		"GIT_AUTHOR_DATE=1000000000 +0000",
		"GIT_COMMITTER_NAME=forebrain-shell-diff",
		"GIT_COMMITTER_EMAIL=forebrain-shell-diff@localhost",
		"GIT_COMMITTER_DATE=1000000000 +0000",
	)
	commit, err := r.gitEnv(ctx, env, timeout, nil, "commit-tree", tree, "-m", "snapshot")
	if err != nil {
		return "", err
	}
	commit = strings.TrimSpace(commit)
	if !shellDiffHashRe.MatchString(commit) {
		return "", fmt.Errorf("shell diff: commit-tree returned %q", commit)
	}
	if err := shellDiffWriteFile(filepath.Join(r.private, "refs", "heads", "main"), []byte(commit+"\n")); err != nil {
		return "", err
	}
	return commit, nil
}

// snapshotFailed is the single recovery path: the private directory goes away,
// the next snapshot rebuilds it from scratch, and two consecutive failures in
// one repository end the watch for this process.
func (r *shellDiffRepo) snapshotFailed(err error) {
	os.RemoveAll(r.private)
	r.private = ""
	r.lastSnap = shellSnapState{}
	r.failures++
	slog.Debug("shell diff: snapshot failed", "repo", r.top, "err", err)
	if r.failures == shellDiffGiveUpAfter {
		slog.Info("shell diff: giving up on repository for this process", "repo", r.top)
	}
}

func shellDiffTimeoutFor(first bool) time.Duration {
	if first {
		return shellDiffFirstTimeout
	}
	if runtime.GOOS == "windows" {
		return 2 * time.Second
	}
	return shellDiffTimeout
}

// snapshot records the work tree's state as a tree in the private repository
// and returns its full state: the tree hash plus the large-file and
// symlink-skip maps the diff comparisons need. The caller holds r.mu.
func (r *shellDiffRepo) snapshot(ctx context.Context) (shellSnapState, error) {
	timeout := shellDiffTimeoutFor(r.lastSnap.tree == "")
	if r.private == "" {
		if err := r.setup(ctx, timeout); err != nil {
			r.snapshotFailed(err)
			return shellSnapState{}, err
		}
	}
	// A stale lock (this process died mid-update once) blocks every write.
	os.Remove(filepath.Join(r.private, "index.lock"))
	statusOut, err := r.gitEnv(ctx, r.privateEnv(true), timeout, nil,
		"status", "--porcelain=v2", "-z", "--untracked-files=normal", "--ignored=no", "--no-renames", "--ignore-submodules=all")
	if err != nil {
		r.snapshotFailed(err)
		return shellSnapState{}, err
	}
	changed := map[string]struct{}{}
	deleted := map[string]struct{}{}
	var untrackedDirs []string
	// ? <path> / 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path> /
	// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
	for _, rec := range strings.Split(statusOut, "\x00") {
		if len(rec) < 2 {
			continue
		}
		switch rec[0] {
		case '?':
			path := rec[2:]
			if strings.HasSuffix(path, "/") {
				untrackedDirs = append(untrackedDirs, strings.TrimSuffix(path, "/"))
			} else if shellDiffPathValid(path) {
				changed[path] = struct{}{}
			}
		case '1':
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path> — the path is
			// everything after the 8th space.
			fields := strings.SplitN(rec, " ", 9)
			if len(fields) < 9 || len(fields[1]) != 2 {
				continue
			}
			switch fields[1][1] {
			case '.':
				// index-only change; the work tree copy did not move
			case 'D':
				if shellDiffPathValid(fields[8]) {
					deleted[fields[8]] = struct{}{}
				}
			default:
				if shellDiffPathValid(fields[8]) {
					changed[fields[8]] = struct{}{}
				}
			}
		case 'u':
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path> — the
			// path is everything after the 10th space.
			fields := strings.SplitN(rec, " ", 11)
			if len(fields) < 11 || len(fields[1]) != 2 {
				continue
			}
			switch fields[1][1] {
			case '.':
			case 'D':
				if shellDiffPathValid(fields[10]) {
					deleted[fields[10]] = struct{}{}
				}
			default:
				if shellDiffPathValid(fields[10]) {
					changed[fields[10]] = struct{}{}
				}
			}
		}
	}
	// Drop the cached large-file signatures of paths that no longer exist.
	// git status cannot see a deleted untracked file, so without this prune
	// a command that removed an untracked large file would compare against a
	// stale signature and never report the deletion. A NEW map is installed:
	// the previous snapshot's map — handed out to an earlier watch as its
	// before-state — keeps the deleted key, which is exactly what the
	// symmetric-difference comparison needs.
	if len(r.lastSnap.large) > 0 {
		liveLarge := make(map[string]string, len(r.lastSnap.large))
		for k, sig := range r.lastSnap.large {
			if _, err := os.Lstat(shellDiffAbsPath(r.top, k)); err == nil {
				liveLarge[k] = sig
			} else if !os.IsNotExist(err) {
				liveLarge[k] = sig // keep on transient stat error rather than dropping
			}
		}
		r.lastSnap.large = liveLarge
	}
	if len(changed) == 0 && len(deleted) == 0 && len(untrackedDirs) == 0 && r.lastSnap.tree != "" && r.lastSnap.large != nil {
		return r.lastSnap, nil
	}
	// A deleted path that is a directory again is an untracked tree, not a
	// removal.
	for path := range deleted {
		if fi, err := os.Lstat(filepath.Join(r.top, filepath.FromSlash(path))); err == nil && fi.IsDir() {
			delete(deleted, path)
			untrackedDirs = append(untrackedDirs, path)
		}
	}
	if err := r.expandUntrackedDirs(ctx, timeout, untrackedDirs, changed); err != nil {
		r.snapshotFailed(err)
		return shellSnapState{}, err
	}
	if len(changed) == 0 && len(deleted) == 0 && r.lastSnap.tree != "" && r.lastSnap.large != nil {
		return r.lastSnap, nil
	}
	kept, newLarge, symlinkSkipped := r.classifyChanged(changed)
	if len(deleted) > 0 {
		paths := shellDiffSortedKeys(deleted)
		if _, err := r.git(ctx, timeout, shellDiffNullJoin(paths), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			r.snapshotFailed(err)
			return shellSnapState{}, err
		}
	}
	if len(kept) > 0 {
		if _, err := r.git(ctx, timeout, shellDiffNullJoin(kept), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
			r.snapshotFailed(err)
			return shellSnapState{}, err
		}
	}
	treeOut, err := r.git(ctx, timeout, nil, "write-tree")
	if err != nil {
		r.snapshotFailed(err)
		return shellSnapState{}, err
	}
	tree := strings.TrimSpace(treeOut)
	if !shellDiffHashRe.MatchString(tree) {
		err := fmt.Errorf("shell diff: write-tree returned %q", tree)
		r.snapshotFailed(err)
		return shellSnapState{}, err
	}
	if tree != r.lastSnap.tree {
		if _, err := r.commitTree(ctx, timeout, tree); err != nil {
			r.snapshotFailed(err)
			return shellSnapState{}, err
		}
	}
	st := shellSnapState{tree: tree, large: newLarge, symlink: symlinkSkipped}
	r.lastSnap = st
	r.failures = 0
	return st, nil
}

func shellDiffSortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func shellDiffNullJoin(paths []string) []byte {
	var b bytes.Buffer
	for _, p := range paths {
		b.WriteString(p)
		b.WriteByte(0)
	}
	return b.Bytes()
}

// expandUntrackedDirs lists the files under untracked directories in batches
// bounded by the argument size, and folds them into the changed set.
func (r *shellDiffRepo) expandUntrackedDirs(ctx context.Context, timeout time.Duration, dirs []string, changed map[string]struct{}) error {
	if len(dirs) == 0 {
		return nil
	}
	sort.Strings(dirs)
	var batch []string
	batchBytes := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		args := append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, batch...)
		out, err := r.git(ctx, timeout, nil, args...)
		if err != nil {
			return err
		}
		for _, p := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
			if p == "" || strings.HasSuffix(p, "/") || !shellDiffPathValid(p) {
				continue
			}
			changed[p] = struct{}{}
		}
		batch = nil
		batchBytes = 0
		return nil
	}
	for _, dir := range dirs {
		arg := dir + "/"
		if batchBytes+len(arg)+1 > shellDiffArgBatchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, arg)
		batchBytes += len(arg) + 1
	}
	return flush()
}

// classifyChanged decides which changed paths enter the private index, which
// are too big to hash (tracked by size+mtime instead), and which are skipped:
// paths under a symlinked directory go into symlinkSkipped (they are reported
// as savepoint gaps, never into the index or the card), and non-files under
// invalid parents are dropped. It returns the kept rel paths, the new
// large-file signature map, and the symlink-skipped rel paths.
func (r *shellDiffRepo) classifyChanged(changed map[string]struct{}) (kept []string, newLarge map[string]string, symlinkSkipped map[string]bool) {
	newLarge = map[string]string{}
	symlinkSkipped = map[string]bool{}
	dirCache := map[string]bool{}
	kept = make([]string, 0, len(changed))
	for _, rel := range shellDiffSortedKeys(changed) {
		abs := filepath.Join(r.top, filepath.FromSlash(rel))
		if !shellDiffParentDirsReal(abs, r.top, dirCache) {
			symlinkSkipped[rel] = true
			continue
		}
		fi, err := os.Lstat(abs)
		switch {
		case os.IsNotExist(err):
			// vanished between status and now; --remove settles it
			kept = append(kept, rel)
		case err != nil:
			// unreadable metadata: not something an index can represent
		case fi.Mode()&os.ModeSymlink != 0:
			kept = append(kept, rel)
		case fi.Mode().IsRegular():
			if fi.Size() > shellDiffMaxHashBytes {
				newLarge[rel] = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
				continue
			}
			f, openErr := os.Open(abs)
			if openErr != nil {
				if os.IsPermission(openErr) {
					newLarge[rel] = "unreadable"
				}
				continue
			}
			f.Close()
			kept = append(kept, rel)
		default:
			// directory, FIFO, device, socket: no snapshot meaning
		}
	}
	return kept, newLarge, symlinkSkipped
}

// shellDiffParentDirsReal reports whether every directory between top and
// abs's parent is a real directory (not a symlink), caching per snapshot.
func shellDiffParentDirsReal(abs, top string, cache map[string]bool) bool {
	// git prints a work-tree root with forward slashes even on Windows, while
	// the paths this walks are native. Without one spelling the comparison
	// never reaches top and every file is dropped as if its parents were
	// missing.
	abs = filepath.Clean(abs)
	top = filepath.Clean(top)
	dir := filepath.Dir(abs)
	for dir != top {
		if dir == string(filepath.Separator) || len(dir) <= len(top) {
			return dir == top
		}
		ok, cached := cache[dir]
		if !cached {
			fi, err := os.Lstat(dir)
			ok = err == nil && fi.IsDir()
			cache[dir] = ok
		}
		if !ok {
			return false
		}
		dir = filepath.Dir(dir)
	}
	return true
}

type shellDiffTreeRecord struct {
	mode1  string
	mode2  string
	sha1   string
	sha2   string
	status string
	path   string
}

func shellDiffAbsPath(top, rel string) string {
	return filepath.Join(top, filepath.FromSlash(rel))
}

func shellDiffAbsPaths(top string, rels []string) []string {
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		out = append(out, shellDiffAbsPath(top, rel))
	}
	if len(out) > shellDiffMaxChangedFiles {
		out = out[:shellDiffMaxChangedFiles]
	}
	return out
}

// excludedAbs reports whether abs is one of the external tool writes resolved
// into the exclude set for this window.
func excludedAbs(abs string, exclude map[string]struct{}) bool {
	if len(exclude) == 0 {
		return false
	}
	_, hit := exclude[resolveForLedger(abs)]
	return hit
}

// underNestedPrefixes reports whether abs lies strictly under one of the
// nested repository roots. The prefixes always compare with a trailing
// separator, so a sibling directory (/a/sub2 vs /a/sub/) never matches.
func underNestedPrefixes(abs string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return false
	}
	cleanAbs := filepath.Clean(abs)
	for _, p := range prefixes {
		if strings.TrimSpace(p) == "" {
			continue
		}
		prefix := strings.TrimSuffix(filepath.Clean(p), string(filepath.Separator)) + string(filepath.Separator)
		if strings.HasPrefix(cleanAbs, prefix) {
			return true
		}
	}
	return false
}

// watchDiffResult is one watch's untruncated view of what moved between its
// before snapshot and a fresh after snapshot. The card reads files (the
// selected display records), totalCount (for MoreFiles), and largeRel; the
// rewind ledger reads records (every non-excluded git tree record, modes
// included), largeDeltaRel (every large-file signature change, for gaps), and
// the before/after large and symlink maps (for the gap decisions that need
// both sides of one watch).
type watchDiffResult struct {
	files         []ShellEditDiffFile   // display candidates (external-filtered, <= shellDiffMaxFiles)
	totalCount    int                   // len(records) + len(largeRel) surviving after external exclusion
	records       []shellDiffTreeRecord // ALL non-excluded git tree records (untruncated, for the ledger)
	largeRel      []string              // non-excluded large-only changed rel paths (card count & Unavailable)
	largeDeltaRel []string              // all large symmetric-difference keys (nested-filtered only) for ledger gaps
	beforeLarge   map[string]string     // this watch's before snapshot large map
	afterSymlink  map[string]bool       // after snapshot's symlink-skip map
	afterLarge    map[string]string     // after snapshot's large map
}

// computeWatchResult snapshots again and reports everything that moved since
// before. The caller holds r.mu. exclude carries the external tool writes of
// the window (already resolved); nestedExclude carries the absolute roots of
// nested repositories this run watches separately, whose changes this watch
// must not count twice.
func (r *shellDiffRepo) computeWatchResult(ctx context.Context, before string, beforeSnap shellSnapState, cwd string, exclude map[string]struct{}, nestedExclude []string) (*watchDiffResult, error) {
	afterSnap, err := r.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	var records []shellDiffTreeRecord
	recordRels := map[string]struct{}{}
	if afterSnap.tree != before {
		timeout := shellDiffTimeoutFor(false)
		out, err := r.git(ctx, timeout, nil,
			"diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv", before, afterSnap.tree)
		if err != nil {
			return nil, err
		}
		// :<mode1> <mode2> <sha1> <sha2> <status>\x00<path>\x00
		fields := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			meta, path := fields[i], fields[i+1]
			parts := strings.Fields(strings.TrimPrefix(meta, ":"))
			if len(parts) < 5 || parts[0] == "" || !shellDiffPathValid(path) {
				continue
			}
			abs := shellDiffAbsPath(r.top, path)
			if excludedAbs(abs, exclude) || underNestedPrefixes(abs, nestedExclude) {
				continue
			}
			rec := shellDiffTreeRecord{
				mode1: parts[0], mode2: parts[1],
				sha1: parts[2], sha2: parts[3],
				status: string(parts[4][0]), path: path,
			}
			records = append(records, rec)
			recordRels[rec.path] = struct{}{}
		}
	}
	// The large-file delta is the symmetric difference of the two snapshots'
	// signature maps: a key present with a different signature, or missing on
	// one side, moved. This is what the ledger's gap decisions read, and it
	// is filtered by nested roots only — the external exclusion applies to it
	// at ledger assembly time, not here.
	var largeDeltaRel []string
	largeDelta := map[string]string{}
	for k, beforeSig := range beforeSnap.large {
		if afterSnap.large[k] != beforeSig {
			largeDelta[k] = beforeSig
		}
	}
	for k, afterSig := range afterSnap.large {
		if beforeSnap.large[k] != afterSig {
			largeDelta[k] = afterSig
		}
	}
	for _, k := range shellDiffSortedKeysStr(largeDelta) {
		if underNestedPrefixes(shellDiffAbsPath(r.top, k), nestedExclude) {
			continue
		}
		largeDeltaRel = append(largeDeltaRel, k)
	}
	// The card's large-only set: delta keys with no git tree record (an
	// untracked large file created or deleted leaves none) and not written by
	// another tool. A path whose record exists (a shrink, or a stale index
	// entry) counts exactly once through records — no double count, no
	// spurious Unavailable.
	var largeRel []string
	for _, k := range largeDeltaRel {
		if _, inRecords := recordRels[k]; inRecords {
			continue
		}
		if excludedAbs(shellDiffAbsPath(r.top, k), exclude) {
			continue
		}
		largeRel = append(largeRel, k)
	}
	if afterSnap.tree == before && len(largeRel) == 0 {
		return &watchDiffResult{
			largeRel: largeRel, largeDeltaRel: largeDeltaRel,
			beforeLarge: beforeSnap.large, afterSymlink: afterSnap.symlink, afterLarge: afterSnap.large,
		}, nil
	}
	// The display selection follows the card's standing rules: empty blobs
	// first, then per-record reads under a wall-clock and count budget, with
	// binary/oversized/hunk-heavy records only counted. The ledger does not
	// read this — it reads records, which carry every record, text or not.
	emptyBlob := shellDiffEmptyBlobSHA1
	if r.sha256 {
		emptyBlob = shellDiffEmptyBlobSHA256
	}
	var files []ShellEditDiffFile
	var rest []shellDiffTreeRecord
	for _, rec := range records {
		if len(files) >= shellDiffMaxFiles {
			rest = append(rest, rec)
			continue
		}
		if rec.status == "A" && rec.sha2 == emptyBlob {
			abs := shellDiffAbsPath(r.top, rec.path)
			files = append(files, ShellEditDiffFile{
				Path: abs, DisplayPath: displayPathRelativeTo(cwd, abs), Status: "created",
			})
			continue
		}
		if rec.status == "D" && rec.sha1 == emptyBlob {
			abs := shellDiffAbsPath(r.top, rec.path)
			files = append(files, ShellEditDiffFile{
				Path: abs, DisplayPath: displayPathRelativeTo(cwd, abs), Status: "deleted",
			})
			continue
		}
		rest = append(rest, rec)
	}
	timeout := shellDiffTimeoutFor(false)
	selectDeadline := time.Now().Add(3 * time.Second)
	examined := 0
	for _, rec := range rest {
		if len(files) >= shellDiffMaxFiles || examined >= shellDiffMaxExamined*2 || time.Now().After(selectDeadline) {
			break
		}
		examined++
		file, ok, err := r.selectRecord(ctx, timeout, rec, cwd)
		if err != nil {
			return nil, err
		}
		if ok {
			files = append(files, file)
		}
	}
	return &watchDiffResult{
		files:         files,
		totalCount:    len(records) + len(largeRel),
		records:       records,
		largeRel:      largeRel,
		largeDeltaRel: largeDeltaRel,
		beforeLarge:   beforeSnap.large,
		afterSymlink:  afterSnap.symlink,
		afterLarge:    afterSnap.large,
	}, nil
}

func shellDiffSortedKeysStr(set map[string]string) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// selectRecord reads one record's two blob sides and turns them into a diff
// file, or reports that the record must only be counted (binary, mode-only,
// oversized, over the hunk limits).
func (r *shellDiffRepo) selectRecord(ctx context.Context, timeout time.Duration, rec shellDiffTreeRecord, cwd string) (ShellEditDiffFile, bool, error) {
	var oldBytes, newBytes []byte
	if rec.status != "A" {
		data, ok, err := r.readBlob(ctx, timeout, rec.sha1)
		if err != nil || !ok {
			return ShellEditDiffFile{}, false, err
		}
		oldBytes = data
	}
	if rec.status != "D" {
		data, ok, err := r.readBlob(ctx, timeout, rec.sha2)
		if err != nil || !ok {
			return ShellEditDiffFile{}, false, err
		}
		newBytes = data
	}
	if shellDiffLooksBinary(oldBytes) || shellDiffLooksBinary(newBytes) || bytes.Equal(oldBytes, newBytes) {
		return ShellEditDiffFile{}, false, nil
	}
	abs := shellDiffAbsPath(r.top, rec.path)
	sum, err := event.Build(abs, oldBytes, newBytes)
	if err != nil {
		return ShellEditDiffFile{}, false, err
	}
	lines, chars := diffHunkUsage(sum.UnifiedDiff)
	if lines > shellDiffMaxHunkLines || chars > shellDiffMaxHunkChars {
		return ShellEditDiffFile{}, false, nil
	}
	status := "updated"
	switch rec.status {
	case "A":
		status = "created"
	case "D":
		status = "deleted"
	}
	return ShellEditDiffFile{
		Path: abs, DisplayPath: displayPathRelativeTo(cwd, abs), Status: status,
		Added: sum.Added, Deleted: sum.Deleted, UnifiedDiff: sum.UnifiedDiff,
	}, true, nil
}

func (r *shellDiffRepo) readBlob(ctx context.Context, timeout time.Duration, sha string) ([]byte, bool, error) {
	sizeOut, err := r.git(ctx, timeout, nil, "cat-file", "-s", sha)
	if err != nil {
		return nil, false, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(sizeOut), 10, 64)
	if err != nil {
		return nil, false, err
	}
	if size > shellDiffMaxBlobBytes {
		return nil, false, nil
	}
	blob, err := r.git(ctx, timeout, nil, "cat-file", "blob", sha)
	if err != nil {
		return nil, false, err
	}
	return []byte(blob), true, nil
}

// blobRead is one cat-file --batch response: the body when the object exists
// and fits the size cap, and the TooLarge flag when it had to be discarded
// (the stream was still kept in sync).
type blobRead struct {
	Data     []byte
	Found    bool
	TooLarge bool
}

// withBlobsBatch streams the named blobs out of one `git cat-file --batch`
// process per call, handing each to visit synchronously. It takes r.mu for
// the whole batch — concurrent snapshot/snapshotFailed on the same repo
// cannot tear r.private out from under a running read — and the caller's ctx
// bounds the wait (the ledger passes a build context with a hard timeout).
// One request is written and fully read before the next, so neither pipe can
// fill; a blob above the hash cap is discarded byte-exactly so the stream
// stays framed; a missing sha carries a two-field header and no body.
func (r *shellDiffRepo) withBlobsBatch(ctx context.Context, shas []string, visit func(sha string, res blobRead)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	seen := map[string]bool{}
	var unique []string
	for _, s := range shas {
		if s == "" || !shellDiffHashRe.MatchString(s) || seen[s] {
			continue
		}
		seen[s] = true
		unique = append(unique, s)
	}
	if len(unique) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, shellDiffGit, "-C", r.top, "--literal-pathspecs", "cat-file", "--batch")
	cmd.Env = r.privateEnv(false)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	reaped := false
	reap := func() {
		if reaped {
			return
		}
		reaped = true
		_ = stdin.Close()
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	defer reap()
	if err := cmd.Start(); err != nil {
		return
	}
	bw := bufio.NewWriter(stdin)
	br := bufio.NewReaderSize(stdout, 64*1024)
	for _, s := range unique {
		if _, err := bw.WriteString(s + "\n"); err != nil {
			return
		}
		if err := bw.Flush(); err != nil {
			return
		}
		line, err := br.ReadString('\n')
		if err != nil {
			// Broken pipe or dead process: the remaining candidates are left
			// unvisited, which the caller treats as missing, never partial.
			visit(s, blobRead{Found: false})
			return
		}
		fields := strings.Fields(strings.TrimRight(line, "\n"))
		if len(fields) != 3 {
			// "<sha> missing" (or anything unframed) carries no body.
			visit(s, blobRead{Found: false})
			continue
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			// Protocol desync: stop reading so no later read can misframe.
			return
		}
		if size > shellDiffMaxHashBytes {
			if _, err := io.CopyN(io.Discard, br, size+1); err != nil {
				return
			}
			visit(s, blobRead{Found: true, TooLarge: true})
			continue
		}
		buf := make([]byte, int(size))
		if _, err := io.ReadFull(br, buf); err != nil {
			return
		}
		var nl [1]byte
		if _, err := io.ReadFull(br, nl[:]); err != nil || nl[0] != '\n' {
			return
		}
		visit(s, blobRead{Data: buf, Found: true})
		// buf is never retained: visit copied or hashed what it needed, and
		// the next iteration replaces it — peak memory is one blob.
	}
	reap()
}

func shellDiffLooksBinary(b []byte) bool {
	if len(b) > 8000 {
		b = b[:8000]
	}
	return bytes.IndexByte(b, 0) >= 0
}

// shellDiffToken identifies one in-flight run. The dummy byte keeps it from
// being zero-sized: Go hands every zero-size allocation the same address, and
// two runs would then share one inflight-map key.
type shellDiffToken struct{ _ byte }

// shellDiffWatch is one repository a shell call's snapshot pair covers, with
// the directory the command entered it from: card paths are relative to it.
// nestedExclude lists the roots of nested repositories this run watches on
// their own, so the outer watch never counts their files twice.
type shellDiffWatch struct {
	repo          *shellDiffRepo
	before        string
	beforeSnap    shellSnapState
	beforeAtMs    int64
	cwd           string
	nestedExclude []string
}

// shellEditDiffRun is one shell call's watch over every repository it may
// change.
type shellEditDiffRun struct {
	mu             sync.Mutex // guards the flags below; never held across release/computeDiff
	watches        []shellDiffWatch
	watchResults   []*watchDiffResult
	lastExternal   map[string]struct{}
	token          *shellDiffToken
	skipped        bool
	left           bool
	shared         bool
	finished       bool
	finishing      bool
	finishDone     chan struct{}
	cachedDiff     *ShellEditDiff
	ledgerRecorded bool
	startedAt      time.Time
	// externalWrites is the seam a test injects to name the tool writes inside
	// its window; nil means the shared tool-write ledger.
	externalWrites func(from, to time.Time) map[string]struct{}
}

// enter registers a token as in flight; a second registration marks every
// in-flight run shared.
func (r *shellDiffRepo) enter(t *shellDiffToken) {
	shellDiffRepos.Lock()
	defer shellDiffRepos.Unlock()
	if r.inflight == nil {
		r.inflight = map[*shellDiffToken]bool{}
	}
	r.inflight[t] = false
	if len(r.inflight) > 1 {
		for k := range r.inflight {
			r.inflight[k] = true
		}
	}
}

// release is idempotent and safe on nil receivers and skipped runs. It holds
// r.mu only for the short flag read/write, never across the registry lock:
// r.mu is never held while shellDiffRepos or a repo mutex is taken.
func (r *shellEditDiffRun) release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.left || len(r.watches) == 0 {
		r.mu.Unlock()
		return
	}
	r.left = true
	watches := append([]shellDiffWatch(nil), r.watches...)
	r.mu.Unlock()

	shared := false
	shellDiffRepos.Lock()
	for _, w := range watches {
		if w.repo.inflight[r.token] {
			shared = true
		}
		delete(w.repo.inflight, r.token)
	}
	shellDiffRepos.Unlock()

	if shared {
		r.mu.Lock()
		r.shared = true
		r.mu.Unlock()
	}
}

// shellDiffWatchDirs returns the directories whose repositories a command may
// change: the directory it starts in, plus every literal directory a top-level
// `cd` clause moves into. A command that crosses repositories
// (`cd repoB && ...`) edits a tree the starting directory's snapshot cannot see.
func shellDiffWatchDirs(command, cwd string) []string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return nil
	}
	current := filepath.Clean(cwd)
	dirs := []string{current}
	seen := map[string]struct{}{current: {}}
	for _, seg := range safety.SplitTopLevelWithSeparators(command) {
		fields := safety.SplitShellWords(seg.Text)
		if len(fields) == 0 || fields[0] != "cd" {
			continue
		}
		target := ""
		for _, arg := range fields[1:] {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			target = arg
			break
		}
		if target == "" || strings.HasPrefix(target, "~") || strings.ContainsAny(target, "$`*?[{") {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(current, target)
		}
		target = filepath.Clean(target)
		current = target
		if _, ok := seen[target]; ok {
			continue
		}
		seen[target] = struct{}{}
		dirs = append(dirs, target)
	}
	return dirs
}

// standaloneRepoFor returns this process's watcher for a non-git directory:
// a private repository of its own under the system temp directory, with no
// alternates into anyone's object store and no seed index — the first
// snapshot indexes the directory from scratch. It never creates or touches a
// .git inside the directory itself.
func standaloneRepoFor(root string) *shellDiffRepo {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	clean := filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	fi, err := os.Stat(clean)
	if err != nil || !fi.IsDir() {
		return nil
	}
	key := "standalone:" + clean
	shellDiffRepos.Lock()
	defer shellDiffRepos.Unlock()
	if r := shellDiffRepos.m[key]; r != nil {
		if r.failures < shellDiffGiveUpAfter {
			return r
		}
		return nil
	}
	r := &shellDiffRepo{
		top:        clean,
		standalone: true,
		sha256:     false,
		private:    "",
		inflight:   map[*shellDiffToken]bool{},
	}
	shellDiffRepos.m[key] = r
	return r
}

// beginShellEditDiff starts watching the repositories a mutating command is
// about to run in: one snapshot before, one after, the pair compared for the
// card and the rewind ledger. watchRoot is the conversation's project root
// when it should be watched even outside git (a non-git coding or office
// directory gets a standalone repo; "" keeps the git-only behaviour).
// Read-only commands never snapshot; a whole-command git tree move snapshots
// for the ledger when a root is watched, but its card stays skipped.
func beginShellEditDiff(ctx context.Context, command, cwd string, readOnly bool, watchRoot string) *shellEditDiffRun {
	if readOnly {
		return nil
	}
	watchRoot = strings.TrimSpace(watchRoot)
	if watchRoot != "" {
		if abs, err := filepath.Abs(watchRoot); err == nil {
			watchRoot = filepath.Clean(abs)
			if resolved, err := filepath.EvalSymlinks(watchRoot); err == nil {
				watchRoot = resolved
			}
		}
	}
	movesAlone := shellCommandMovesGitTreeAlone(command)
	if movesAlone && watchRoot == "" {
		return &shellEditDiffRun{skipped: true}
	}
	run := &shellEditDiffRun{token: &shellDiffToken{}, startedAt: time.Now(), skipped: movesAlone}
	seen := map[*shellDiffRepo]struct{}{}
	for _, dir := range shellDiffWatchDirs(command, cwd) {
		repo := shellDiffRepoFor(ctx, dir)
		if repo == nil {
			continue
		}
		if _, dup := seen[repo]; dup {
			continue
		}
		seen[repo] = struct{}{}
		repo.enter(run.token)
		repo.mu.Lock()
		snap, err := repo.snapshot(ctx)
		repo.mu.Unlock()
		w := shellDiffWatch{repo: repo, before: snap.tree, beforeSnap: snap, beforeAtMs: time.Now().UnixMilli(), cwd: dir}
		if err != nil {
			w.before = ""
		}
		run.watches = append(run.watches, w)
	}
	// The project root itself is watched even when the command never enters
	// it (the cwd may sit in a nested repo, or outside it). When a nested
	// repository's root lies inside watchRoot, the outer watch excludes that
	// subtree's paths — the nested watch already reports them.
	if watchRoot != "" && !pathContainsAnyWatch(watchRoot, run.watches) {
		repo := shellDiffRepoFor(ctx, watchRoot)
		if repo == nil {
			repo = standaloneRepoFor(watchRoot)
		}
		if repo != nil {
			if _, dup := seen[repo]; !dup {
				seen[repo] = struct{}{}
				repo.enter(run.token)
				repo.mu.Lock()
				snap, err := repo.snapshot(ctx)
				repo.mu.Unlock()
				w := shellDiffWatch{repo: repo, before: snap.tree, beforeSnap: snap, beforeAtMs: time.Now().UnixMilli(), cwd: watchRoot}
				if err != nil {
					w.before = ""
				}
				run.watches = append(run.watches, w)
			}
		}
	}
	// Any watch whose repo root contains another watch's root excludes the
	// inner watch's paths, so the same file never counts twice (once under
	// the nested repo's watch, once under the containing one).
	for i := range run.watches {
		w := &run.watches[i]
		for j := range run.watches {
			other := &run.watches[j]
			if other == w {
				continue
			}
			if rel, err := filepath.Rel(w.repo.top, other.repo.top); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				w.nestedExclude = append(w.nestedExclude, other.repo.top)
			}
		}
	}
	if len(run.watches) == 0 && !run.skipped {
		return nil
	}
	return run
}

// pathContainsAnyWatch reports whether any watched repository's root contains
// the given directory (the watch already covers it, or covers a parent of it).
func pathContainsAnyWatch(dir string, watches []shellDiffWatch) bool {
	for _, w := range watches {
		if pathWithinRoot(dir, w.repo.top) {
			return true
		}
	}
	return false
}

// pathWithinRoot reports whether root contains dir or equals it.
func pathWithinRoot(dir, root string) bool {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// computeDiff is the one diff computation every command outcome shares: the
// snapshot comparison per watch (its results kept for the ledger even when
// the card is skipped), the external-write exclusion before any truncation,
// and the shared/tree-moved flags. It runs with the run already released, so
// r.shared holds its final value. The caller does not hold r.mu.
func (r *shellEditDiffRun) computeDiff(ctx context.Context, command string) *ShellEditDiff {
	// The snapshot pairs answer "what changed on disk during the window", not
	// "what did this command change": exclude the paths any forebrain tool of
	// this user announced inside it, whichever process it ran in (plan 180,
	// plan 186). Computed once, stored for the ledger's reuse.
	external := r.externalWrites
	if external == nil {
		external = toolWritesBetween
	}
	exclude := external(r.startedAt, time.Now())
	r.mu.Lock()
	r.lastExternal = exclude
	r.mu.Unlock()

	var (
		allFiles    []ShellEditDiffFile
		changed     []string
		totalCount  int
		unavailable bool
	)
	r.mu.Lock()
	watches := append([]shellDiffWatch(nil), r.watches...)
	if r.watchResults == nil {
		r.watchResults = make([]*watchDiffResult, len(watches))
	}
	results := r.watchResults
	r.mu.Unlock()
	for i, w := range watches {
		if w.before == "" {
			// No before snapshot: the card can only mark itself unavailable,
			// and the ledger records a snapshot_before_failed gap.
			unavailable = true
			continue
		}
		w.repo.mu.Lock()
		wr, err := w.repo.computeWatchResult(ctx, w.before, w.beforeSnap, w.cwd, exclude, w.nestedExclude)
		w.repo.mu.Unlock()
		if err != nil {
			unavailable = true
			continue
		}
		results[i] = wr
		allFiles = append(allFiles, wr.files...)
		totalCount += wr.totalCount
		for _, rec := range wr.records {
			changed = append(changed, shellDiffAbsPath(w.repo.top, rec.path))
		}
		for _, rel := range wr.largeRel {
			changed = append(changed, shellDiffAbsPath(w.repo.top, rel))
		}
		unavailable = unavailable || len(wr.largeRel) > 0
	}

	// A tree-mover command's card keeps its standing skipped marker; the
	// watch results it filled above are exactly what the ledger reads.
	if r.skipped {
		return &ShellEditDiff{Files: []ShellEditDiffFile{}, Skipped: true}
	}
	if len(allFiles) > shellDiffMaxFiles {
		allFiles = allFiles[:shellDiffMaxFiles]
	}
	more := totalCount - len(allFiles)
	if more < 0 {
		more = 0
	}
	if len(changed) > shellDiffMaxChangedFiles {
		changed = changed[:shellDiffMaxChangedFiles]
	}
	if len(allFiles) == 0 && more == 0 && len(changed) == 0 && !unavailable {
		if r.shared {
			return &ShellEditDiff{Files: []ShellEditDiffFile{}, Shared: true}
		}
		return nil
	}
	return &ShellEditDiff{
		Files:        allFiles,
		MoreFiles:    more,
		ChangedFiles: changed,
		Unavailable:  unavailable,
		Shared:       r.shared,
		TreeMoved:    shellCommandMovesGitTree(command),
	}
}

// finish compares against the before snapshots once the command completed. A
// command that failed or was cancelled still had its writes land, so they are
// reported too (owner 2026-11-18 「纳入本期根治」): the card tells the truth
// about what the command did to the tree, and the turn-end deliverable top-up
// reads the same payload.
//
// finish is idempotent and concurrency-safe: the first caller computes under
// a two-phase lock (the flags move under r.mu, the computation runs strictly
// outside it — release and computeDiff never run with r.mu held, so there is
// no self-deadlock and no lock-order inversion), later callers get the cached
// result. This is what lets the ledger hook call finish again on early-return
// paths without recomputing or touching the card twice.
func (r *shellEditDiffRun) finish(ctx context.Context, command string, exitCode int, runErr error) *ShellEditDiff {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.finished {
		out := r.cachedDiff
		r.mu.Unlock()
		return out
	}
	if r.finishing {
		done := r.finishDone
		r.mu.Unlock()
		if done != nil {
			// The computing caller always closes done before returning; the
			// wait is bounded by its own budget, never unbounded.
			<-done
		}
		r.mu.Lock()
		out := r.cachedDiff
		r.mu.Unlock()
		return out
	}
	r.finishing = true
	r.finishDone = make(chan struct{})
	done := r.finishDone
	r.mu.Unlock()
	var out *ShellEditDiff
	defer func() {
		r.mu.Lock()
		r.finished = true
		r.cachedDiff = out
		r.finishing = false
		close(done)
		r.mu.Unlock()
	}()

	r.release()
	failed := ctx.Err() != nil || runErr != nil || shellExitIsFailure(command, exitCode)
	if failed {
		// The internal git calls each carry their own sub-second timeout; the
		// outer bound must cover the after-snapshot plus the per-file records,
		// so it takes the first-snapshot ceiling rather than the steady one —
		// a deadline tighter than the work would turn a real diff into an
		// Unavailable marker the failure card was never allowed to show.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shellDiffFirstTimeout)
		defer cancel()
		out = r.computeDiff(dctx, command)
		if r.skipped {
			out = nil
		}
		return out
	}
	out = r.computeDiff(ctx, command)
	return out
}

// shellExitIsFailure maps an exit code to "did this command fail" using the
// semantics of its last segment: search tools report findings through code 1,
// so only 2+ is failure for them (and for git diff / git grep).
func shellExitIsFailure(command string, code int) bool {
	segs := safety.SplitTopLevelWithSeparators(command)
	last := ""
	if len(segs) > 0 {
		last = segs[len(segs)-1].Text
	}
	fields := strings.Fields(last)
	if len(fields) == 0 {
		return code != 0
	}
	switch fields[0] {
	case "grep", "rg", "egrep", "fgrep", "find", "diff", "test", "[":
		return code >= 2
	}
	if fields[0] == "git" {
		switch shellDiffGitSubcommand(fields) {
		case "diff", "grep":
			return code >= 2
		}
	}
	return code != 0
}

// shellDiffGitSubcommand returns the first word after git that is not an
// option, skipping the value of -C/-c.
func shellDiffGitSubcommand(fields []string) string {
	for i := 1; i < len(fields); i++ {
		w := fields[i]
		if w == "-C" || w == "-c" {
			i++
			continue
		}
		if strings.HasPrefix(w, "-") {
			continue
		}
		return w
	}
	return ""
}

// The git subcommands that move the working tree themselves; a diff under
// them would attribute git's moves to the command.
var shellDiffGitTreeMovers = map[string]bool{
	"checkout": true, "switch": true, "stash": true, "pull": true, "merge": true,
	"rebase": true, "reset": true, "restore": true, "clean": true,
	"cherry-pick": true, "revert": true,
}

// shellDiffTreeMoveAlone matches a command that is nothing but one of those
// git subcommands (with an optional sudo).
var shellDiffTreeMoveAlone = regexp.MustCompile("^[ \t]*(?:sudo[ \t]+)?git[ \t]+(?:checkout|switch|stash|pull|merge|rebase|reset|restore|clean|cherry-pick|revert)(?:[ \t]+[A-Za-z0-9._/@~^][A-Za-z0-9._/@~^-]*){0,16}\\s*$")

func shellCommandMovesGitTreeAlone(command string) bool {
	return shellDiffTreeMoveAlone.MatchString(command)
}

// shellCommandMovesGitTree reports whether any top-level segment of the
// command is one of the tree-moving git subcommands.
func shellCommandMovesGitTree(command string) bool {
	for _, seg := range safety.SplitTopLevelWithSeparators(command) {
		fields := safety.SplitShellWords(seg.Text)
		if len(fields) > 0 && fields[0] == "sudo" {
			fields = fields[1:]
		}
		if len(fields) > 0 && fields[0] == "git" && shellDiffGitTreeMovers[shellDiffGitSubcommand(fields)] {
			return true
		}
	}
	return false
}

// CloseShellDiffRepos detaches every watcher and removes its private repository
// directory, then leaves the registry empty. It runs once as the process exits
// (cmd/forebrain's Execute): without it a run that captured one shell command
// leaves a private git dir — with a copy of the user's index — behind until some
// other process's 24-hour sweep finds it. Safe to call more than once.
func CloseShellDiffRepos() {
	shellDiffRepos.Lock()
	tops := make([]string, 0, len(shellDiffRepos.m))
	for top := range shellDiffRepos.m {
		tops = append(tops, top)
	}
	shellDiffRepos.Unlock()
	for _, top := range tops {
		forgetShellDiffRepo(top)
	}
}

// forgetShellDiffRepo detaches one repository's watcher and removes its private
// directory. The test fixtures call it between cases; CloseShellDiffRepos calls
// it for every repository at exit. Both the git-discovered key and the
// standalone keys of the same directory are dropped, so tests never leak a
// standalone watcher across cases.
func forgetShellDiffRepo(top string) {
	clean := filepath.Clean(top)
	resolved := clean
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		resolved = r
	}
	shellDiffRepos.Lock()
	r := shellDiffRepos.m[top]
	delete(shellDiffRepos.m, top)
	delete(shellDiffRepos.m, "standalone:"+clean)
	delete(shellDiffRepos.m, "standalone:"+resolved)
	shellDiffRepos.Unlock()
	if r != nil {
		os.RemoveAll(r.private)
	}
}

// shellLedgerMaxPaths is the most files one shell command may record in the
// rewind ledger; anything beyond it is recorded as a command_path_cap gap.
// A var so tests can shrink it.
var shellLedgerMaxPaths = 2000

// shellLedgerCandidate is one git tree record the rewind ledger may carry,
// keyed by its canonical path across all of the command's watches.
type shellLedgerCandidate struct {
	path        string // canonical path via resolveForLedger
	rel         string // repo-relative git path (rec.path)
	repo        *shellDiffRepo
	rec         shellDiffTreeRecord
	beforeAtMs  int64
	beforeLarge map[string]string // this watch's before-snapshot large map
}

// recordShellLedger records a shell command's working-tree writes in the
// rewind ledger, on every exit path of the shell tool: normal completion,
// timeout, cancellation, sandbox denial, a failed approval request. It never
// touches the card output — the card was finished by (or will be finished
// through) the same idempotent finish, and only the ledger reads what this
// computes. Failures are logged, never raised: a ledger append must not turn
// a finished command into a failed one.
func (s *State) recordShellLedger(ctx context.Context, command string, r *shellEditDiffRun) {
	if !s.savepointEnabled(ctx) || r == nil || ConversationSessionIDFromContext(ctx) == "" {
		return
	}
	// Make sure the snapshot family finished, even on an early return that
	// never reached the card's finish: without it there is no after state to
	// compare against.
	r.mu.Lock()
	fin := r.finished
	r.mu.Unlock()
	if !fin {
		_ = r.finish(context.WithoutCancel(ctx), command, 1, errors.New("shell exited early"))
	}
	r.mu.Lock()
	if r.ledgerRecorded {
		r.mu.Unlock()
		return
	}
	r.ledgerRecorded = true
	watches := append([]shellDiffWatch(nil), r.watches...)
	results := append([]*watchDiffResult(nil), r.watchResults...)
	external := r.lastExternal
	r.mu.Unlock()
	if external == nil {
		external = toolWritesBetween(r.startedAt, time.Now())
	}

	// The build budget covers the snapshot, blob and snapshot-write reads;
	// the ledger's SQL persistence below runs on its own fresh context, so
	// rows already computed still land after this deadline passes.
	dctx, cancelBuild := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancelBuild()

	gapsMap := map[string]state.SavepointGap{}
	addGap := func(path, reason string) {
		canon := resolveForLedger(path)
		gapsMap[canon] = state.SavepointGap{Path: canon, Reason: reason}
	}

	for i := range watches {
		w := watches[i]
		if w.before == "" {
			addGap(w.repo.top, "snapshot_before_failed")
			continue
		}
		if results[i] == nil {
			w.repo.mu.Lock()
			wr, err := w.repo.computeWatchResult(dctx, w.before, w.beforeSnap, w.cwd, external, w.nestedExclude)
			w.repo.mu.Unlock()
			if err != nil || wr == nil {
				addGap(w.repo.top, "snapshot_failed")
				continue
			}
			results[i] = wr
		}
	}
	candMap := map[string]shellLedgerCandidate{}
	for i := range watches {
		w := watches[i]
		wr := results[i]
		if wr == nil || w.before == "" {
			continue
		}
		inRecords := map[string]struct{}{}
		for _, rec := range wr.records {
			inRecords[rec.path] = struct{}{}
		}
		// Large-file gaps: signature deltas with no git record behind them —
		// an untracked large file created or deleted. Deltas whose key does
		// have a record are handled by the before-large guard below, so a
		// path is never both a row and this gap.
		for _, k := range wr.largeDeltaRel {
			if _, in := inRecords[k]; in {
				continue
			}
			abs := shellDiffAbsPath(w.repo.top, k)
			if excludedAbs(abs, external) {
				continue
			}
			addGap(abs, "large_or_unreadable")
		}
		// Symlinked-directory paths, from either side of the window: they are
		// recorded as gaps when the path currently exists, so the rewind
		// dialog can say the savepoint leaves them alone.
		symlinkRels := map[string]bool{}
		for rel := range w.beforeSnap.symlink {
			symlinkRels[rel] = true
		}
		for rel := range wr.afterSymlink {
			symlinkRels[rel] = true
		}
		for rel := range symlinkRels {
			abs := shellDiffAbsPath(w.repo.top, rel)
			if excludedAbs(abs, external) {
				continue
			}
			canon := resolveForLedger(abs)
			// Only paths that currently exist on disk become gaps.
			if _, err := os.Stat(canon); err != nil {
				continue
			}
			addGap(canon, "symlinked_dir")
		}
		// Candidates from the watch's untruncated records (already filtered
		// by external writes and nested roots inside computeWatchResult,
		// re-checked cheaply here).
		for _, rec := range wr.records {
			abs := shellDiffAbsPath(w.repo.top, rec.path)
			if excludedAbs(abs, external) {
				continue
			}
			canon := resolveForLedger(abs)
			if _, exists := candMap[canon]; exists {
				// First watch in deterministic order wins: its before
				// snapshot is the earliest one.
				continue
			}
			candMap[canon] = shellLedgerCandidate{
				path: canon, rel: rec.path, repo: w.repo, rec: rec,
				beforeAtMs: w.beforeAtMs, beforeLarge: w.beforeSnap.large,
			}
		}
	}
	cands := make([]shellLedgerCandidate, 0, len(candMap))
	for _, c := range candMap {
		cands = append(cands, c)
	}
	sort.Slice(cands, func(a, b int) bool { return cands[a].path < cands[b].path })
	for i := shellLedgerMaxPaths; i < len(cands); i++ {
		addGap(cands[i].path, "command_path_cap")
	}
	if len(cands) > shellLedgerMaxPaths {
		cands = cands[:shellLedgerMaxPaths]
	}
	n := len(cands)
	// The before-large guard runs before any blob read, for every status: a
	// file that was large (or unreadable) at command start carries no true
	// pre-command bytes anywhere git can reach — a D record may cite a stale
	// earlier small blob, an M record a stale index entry — so it becomes a
	// gap and never a ledger row.
	skipLargeBefore := make([]bool, n)
	for i := 0; i < n; i++ {
		if _, wasLarge := cands[i].beforeLarge[cands[i].rel]; wasLarge {
			skipLargeBefore[i] = true
			addGap(cands[i].path, "large_or_unreadable")
		}
	}

	beforeSnapshotPaths := make([]string, n)
	beforeOK := make([]bool, n)
	beforeReason := make([]string, n)
	afterSHA := make([]string, n)
	for i := range beforeReason {
		beforeReason[i] = "snapshot_failed"
	}
	// Before blobs, one cat-file --batch process per repository group.
	byRepo := map[*shellDiffRepo][]int{}
	for i := 0; i < n; i++ {
		if skipLargeBefore[i] {
			continue
		}
		byRepo[cands[i].repo] = append(byRepo[cands[i].repo], i)
	}
	for repo, indices := range byRepo {
		var beforeSHAs []string
		pendingBySHA := map[string][]int{}
		for _, i := range indices {
			if cands[i].rec.status == "A" {
				continue
			}
			beforeSHAs = append(beforeSHAs, cands[i].rec.sha1)
			pendingBySHA[cands[i].rec.sha1] = append(pendingBySHA[cands[i].rec.sha1], i)
		}
		repo.withBlobsBatch(dctx, beforeSHAs, func(sha string, res blobRead) {
			for _, i := range pendingBySHA[sha] {
				switch {
				case res.Found && !res.TooLarge && dctx.Err() == nil:
					p, err := s.SnapshotBeforeWrite(dctx, cands[i].path, res.Data, true)
					if err == nil && p != "" {
						beforeSnapshotPaths[i] = p
						beforeOK[i] = true
					}
				case res.Found && res.TooLarge:
					beforeReason[i] = "large_or_unreadable"
				}
			}
		})
	}
	// After blobs, hashed in the same streaming way: the ledger stores the
	// digest, never the bytes.
	for repo, indices := range byRepo {
		var afterSHAs []string
		pendingAfterBySHA := map[string][]int{}
		for _, i := range indices {
			if cands[i].rec.status == "D" {
				continue
			}
			afterSHAs = append(afterSHAs, cands[i].rec.sha2)
			pendingAfterBySHA[cands[i].rec.sha2] = append(pendingAfterBySHA[cands[i].rec.sha2], i)
		}
		repo.withBlobsBatch(dctx, afterSHAs, func(sha string, res blobRead) {
			for _, i := range pendingAfterBySHA[sha] {
				if res.Found && !res.TooLarge {
					sum := sha256.Sum256(res.Data)
					afterSHA[i] = hex.EncodeToString(sum[:])
				}
			}
		})
	}

	rows := make([]state.FileChange, 0, n)
	for i := 0; i < n; i++ {
		if skipLargeBefore[i] {
			continue
		}
		if dctx.Err() != nil {
			addGap(cands[i].path, "snapshot_budget")
			continue
		}
		existedBefore := cands[i].rec.status != "A"
		deleted := cands[i].rec.status == "D"
		if existedBefore && !beforeOK[i] {
			addGap(cands[i].path, beforeReason[i])
			continue
		}
		beforeMode := 0o100644
		if existedBefore {
			if m, err := strconv.ParseUint(cands[i].rec.mode1, 8, 32); err == nil && m > 0 {
				beforeMode = int(m)
			}
		}
		rows = append(rows, state.FileChange{
			Path:           cands[i].path,
			ExistedBefore:  existedBefore,
			BeforeSnapshot: beforeSnapshotPaths[i],
			BeforeMode:     beforeMode,
			AfterSHA256:    afterSHA[i],
			Deleted:        deleted,
			Origin:         "shell",
			CreatedAtMs:    cands[i].beforeAtMs,
		})
	}
	gaps := make([]state.SavepointGap, 0, len(gapsMap))
	for _, p := range shellDiffSortedKeysStr2(gapsMap) {
		gaps = append(gaps, gapsMap[p])
	}
	// Persist on a fresh context: the build budget above may already be
	// spent, and rows and gaps that were computed must still be written.
	pctx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelPersist()
	if err := s.writeShellLedgerRows(pctx, rows); err != nil {
		slog.WarnContext(ctx, "shell ledger write failed", "err", err)
	}
	if err := s.writeShellLedgerGaps(pctx, gaps); err != nil {
		slog.WarnContext(ctx, "shell ledger gap write failed", "err", err)
	}
}

// shellDiffSortedKeysStr2 sorts a path-keyed map for deterministic output.
func shellDiffSortedKeysStr2(set map[string]state.SavepointGap) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
